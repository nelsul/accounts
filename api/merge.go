package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// "accounts merge" turns the people of the apps into accounts, once, when the account
// service starts. It reads the users and friendships of Games Night and Cotinha (read-only),
// copies the photos into this service's bucket and joins the friends (merge_friends.go).
// Without MERGE_APPLY=true it only prints what it would do.
//
// Rules (decided by Nelson on 2026-11-29):
//   - the same email in both apps is one person, one account;
//   - Games Night wins: its name, @ and photo come first, Cotinha only fills what is missing;
//   - friends are the same in every app: friends in either app are friends;
//   - accounts that already exist are left alone, so running it again is safe.

// SourceUser is a person as one app has them.
type SourceUser struct {
	App       string // "gamesnight" or "cotinha"
	Email     string
	Name      string
	Handle    string
	AvatarKey string
	CreatedAt time.Time
}

// PlannedAccount is an account the merge will create.
type PlannedAccount struct {
	Email     string
	Name      string
	Handle    string
	Avatar    *SourceUser // whose photo is copied, nil for none
	CreatedAt time.Time
	Apps      []string
	Notes     []string
}

// planMerge applies the rules. Sources come in priority order (Games Night first).
func planMerge(sources ...[]SourceUser) []PlannedAccount {
	byEmail := map[string]*PlannedAccount{}
	var order []string
	for _, users := range sources {
		for _, u := range users {
			email := strings.ToLower(strings.TrimSpace(u.Email))
			if email == "" {
				continue
			}
			p, ok := byEmail[email]
			if !ok {
				p = &PlannedAccount{Email: email, CreatedAt: u.CreatedAt}
				byEmail[email] = p
				order = append(order, email)
			}
			p.Apps = append(p.Apps, u.App)
			if u.CreatedAt.Before(p.CreatedAt) {
				p.CreatedAt = u.CreatedAt
			}
			name, handle := strings.TrimSpace(u.Name), strings.ToLower(strings.TrimSpace(u.Handle))
			switch {
			case p.Name == "":
				p.Name = name
			case name != "" && name != p.Name:
				p.Notes = append(p.Notes, fmt.Sprintf("name %q from %s not used", name, u.App))
			}
			switch {
			case p.Handle == "":
				p.Handle = handle
			case handle != "" && handle != p.Handle:
				p.Notes = append(p.Notes, fmt.Sprintf("@%s from %s not used", handle, u.App))
			}
			if p.Avatar == nil && u.AvatarKey != "" {
				p.Avatar = &u
			}
		}
	}
	out := make([]PlannedAccount, 0, len(order))
	for _, e := range order {
		out = append(out, *byEmail[e])
	}
	// The same @ for two different people: the first (higher priority) keeps it.
	owner := map[string]string{}
	for i := range out {
		p := &out[i]
		if p.Handle == "" {
			continue
		}
		if other, taken := owner[p.Handle]; taken {
			p.Notes = append(p.Notes, fmt.Sprintf("@%s already belongs to %s: left without a @ to pick a new one", p.Handle, other))
			p.Handle = ""
			continue
		}
		owner[p.Handle] = p.Email
	}
	slices.SortStableFunc(out, func(a, b PlannedAccount) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return out
}

type mergeSource struct {
	app    string
	dbURL  string
	bucket string
	s3     *minio.Client
}

func runMerge(log *slog.Logger) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	apply := os.Getenv("MERGE_APPLY") == "true"
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Games Night first: it wins every tie.
	var sources []mergeSource
	for _, s := range []struct{ app, prefix string }{{"gamesnight", "GAMESNIGHT"}, {"cotinha", "COTINHA"}} {
		src := mergeSource{app: s.app, dbURL: os.Getenv(s.prefix + "_DATABASE_URL"), bucket: os.Getenv(s.prefix + "_S3_BUCKET")}
		if src.dbURL == "" || src.bucket == "" {
			return fmt.Errorf("%s_DATABASE_URL and %s_S3_BUCKET are required", s.prefix, s.prefix)
		}
		src.s3, err = minio.New(cmp.Or(os.Getenv(s.prefix+"_S3_ENDPOINT"), cfg.S3Endpoint), &minio.Options{
			Creds: credentials.NewStaticV4(
				cmp.Or(os.Getenv(s.prefix+"_S3_ACCESS_KEY"), cfg.S3AccessKey),
				cmp.Or(os.Getenv(s.prefix+"_S3_SECRET_KEY"), cfg.S3SecretKey), ""),
			Secure: cfg.S3UseSSL,
			Region: cfg.S3Region,
		})
		if err != nil {
			return err
		}
		sources = append(sources, src)
	}

	lists := make([][]SourceUser, len(sources))
	for i, src := range sources {
		if lists[i], err = readSourceUsers(ctx, src); err != nil {
			return fmt.Errorf("%s: %w", src.app, err)
		}
	}
	plan := planMerge(lists...)

	db, err := connectDB(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := migrate(ctx, db, log); err != nil {
		return err
	}
	store, err := NewStorage(ctx, cfg)
	if err != nil {
		return err
	}
	bySource := map[string]mergeSource{}
	for _, s := range sources {
		bySource[s.app] = s
	}

	fmt.Printf("%d people in Games Night, %d in Cotinha, %d accounts in the plan\n\n", len(lists[0]), len(lists[1]), len(plan))
	created, skipped := 0, 0
	for _, p := range plan {
		var exists bool
		if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM accounts WHERE email = $1)`, p.Email).Scan(&exists); err != nil {
			return err
		}
		photo := "no photo"
		if p.Avatar != nil {
			photo = "photo from " + p.Avatar.App
		}
		line := fmt.Sprintf("%-38s %-24s @%-22s %-20s %s", p.Email, p.Name, p.Handle, strings.Join(p.Apps, "+"), photo)
		if exists {
			fmt.Println("  exists  ", line)
			skipped++
			continue
		}
		fmt.Println("  new     ", line)
		for _, n := range p.Notes {
			fmt.Println("            ↳", n)
		}
		if !apply {
			continue
		}
		if err := createAccount(ctx, db, store, bySource, p); err != nil {
			return fmt.Errorf("%s: %w", p.Email, err)
		}
		created++
	}
	if apply {
		fmt.Printf("\n%d accounts created, %d already there.\n", created, skipped)
	}

	links := make([]SourceLinks, len(sources))
	for i, src := range sources {
		if links[i], err = readSourceLinks(ctx, src); err != nil {
			return fmt.Errorf("%s friends: %w", src.app, err)
		}
	}
	if err := mergeFriends(ctx, db, planFriends(links...), apply); err != nil {
		return err
	}
	if !apply {
		fmt.Printf("\nNothing was written. Run again with MERGE_APPLY=true to create the accounts and friendships.\n")
	}
	return nil
}

func readSourceUsers(ctx context.Context, src mergeSource) ([]SourceUser, error) {
	conn, err := pgx.Connect(ctx, src.dbURL)
	if err != nil {
		return nil, err
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `SET default_transaction_read_only = on`); err != nil {
		return nil, err
	}
	// Games Night bots have no email and stay out.
	rows, err := conn.Query(ctx, `
		SELECT email::text, name, coalesce(handle::text, ''), coalesce(avatar_key, ''), created_at
		FROM users WHERE email IS NOT NULL ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SourceUser
	for rows.Next() {
		u := SourceUser{App: src.app}
		if err := rows.Scan(&u.Email, &u.Name, &u.Handle, &u.AvatarKey, &u.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// createAccount writes one account and copies its photo, all or nothing.
func createAccount(ctx context.Context, db interface {
	Begin(context.Context) (pgx.Tx, error)
}, store *Storage, sources map[string]mergeSource, p PlannedAccount) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var handle *string
	if p.Handle != "" {
		handle = &p.Handle
	}
	var id string
	if err := tx.QueryRow(ctx, `
		INSERT INTO accounts (email, name, handle, created_at) VALUES ($1, $2, $3, $4) RETURNING id`,
		p.Email, p.Name, handle, p.CreatedAt).Scan(&id); err != nil {
		return err
	}
	if p.Avatar != nil {
		src, ok := sources[p.Avatar.App]
		if !ok {
			return errors.New("unknown photo source " + p.Avatar.App)
		}
		obj, err := src.s3.GetObject(ctx, src.bucket, p.Avatar.AvatarKey, minio.GetObjectOptions{})
		if err != nil {
			return fmt.Errorf("read photo: %w", err)
		}
		data, err := io.ReadAll(io.LimitReader(obj, maxImageBytes+1))
		obj.Close()
		if err != nil {
			return fmt.Errorf("read photo %s: %w", p.Avatar.AvatarKey, err)
		}
		ext := strings.ToLower(extOf(p.Avatar.AvatarKey))
		ctype := "application/octet-stream"
		for t, e := range imageTypes {
			if e == ext {
				ctype = t
			}
		}
		key, err := store.Put(ctx, "avatars/"+id, ext, ctype, data)
		if err != nil {
			return fmt.Errorf("write photo: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE accounts SET avatar_key = $1 WHERE id = $2`, key, id); err != nil {
			store.Delete(ctx, key)
			return err
		}
	}
	return tx.Commit(ctx)
}
