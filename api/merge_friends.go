package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Friends are the same in every app, so the merge joins what each app had, by email:
//   - friends in either app are friends;
//   - a pending request stays pending, unless the two are already friends;
//   - two people who asked each other (in the same or different apps) become friends;
//   - a "not for a day" block that is still running stays.

// SourceLinks is what one app knows about who is friends with whom.
type SourceLinks struct {
	Friends  [][2]string // email pairs
	Requests []SourceRequest
	Blocks   []SourceBlock
}

type SourceRequest struct {
	From, To  string
	CreatedAt time.Time
}

type SourceBlock struct {
	Blocker, Blocked string
	Until            time.Time
}

// PlannedFriends is what the merge writes.
type PlannedFriends struct {
	Friends  [][2]string // sorted pairs
	Requests []SourceRequest
	Blocks   []SourceBlock
}

func pairKey(x, y string) [2]string {
	x, y = strings.ToLower(x), strings.ToLower(y)
	if x < y {
		return [2]string{x, y}
	}
	return [2]string{y, x}
}

func planFriends(sources ...SourceLinks) PlannedFriends {
	friends := map[[2]string]bool{}
	for _, s := range sources {
		for _, f := range s.Friends {
			if f[0] != f[1] {
				friends[pairKey(f[0], f[1])] = true
			}
		}
	}
	// The oldest pending request for each direction.
	pending := map[[2]string]SourceRequest{}
	for _, s := range sources {
		for _, r := range s.Requests {
			r.From, r.To = strings.ToLower(r.From), strings.ToLower(r.To)
			if r.From == r.To || friends[pairKey(r.From, r.To)] {
				continue
			}
			k := [2]string{r.From, r.To}
			if old, ok := pending[k]; !ok || r.CreatedAt.Before(old.CreatedAt) {
				pending[k] = r
			}
		}
	}
	var out PlannedFriends
	for k, r := range pending {
		if _, crossed := pending[[2]string{k[1], k[0]}]; crossed {
			friends[pairKey(k[0], k[1])] = true
			continue
		}
		out.Requests = append(out.Requests, r)
	}
	blocks := map[[2]string]SourceBlock{}
	for _, s := range sources {
		for _, b := range s.Blocks {
			b.Blocker, b.Blocked = strings.ToLower(b.Blocker), strings.ToLower(b.Blocked)
			k := [2]string{b.Blocker, b.Blocked}
			if old, ok := blocks[k]; !ok || b.Until.After(old.Until) {
				blocks[k] = b
			}
		}
	}
	for _, b := range blocks {
		out.Blocks = append(out.Blocks, b)
	}
	for k := range friends {
		out.Friends = append(out.Friends, k)
	}
	sort.Slice(out.Friends, func(i, j int) bool {
		return out.Friends[i][0]+" "+out.Friends[i][1] < out.Friends[j][0]+" "+out.Friends[j][1]
	})
	sort.Slice(out.Requests, func(i, j int) bool { return out.Requests[i].CreatedAt.Before(out.Requests[j].CreatedAt) })
	sort.Slice(out.Blocks, func(i, j int) bool {
		return out.Blocks[i].Blocker+out.Blocks[i].Blocked < out.Blocks[j].Blocker+out.Blocks[j].Blocked
	})
	return out
}

func readSourceLinks(ctx context.Context, src mergeSource) (SourceLinks, error) {
	var out SourceLinks
	conn, err := pgx.Connect(ctx, src.dbURL)
	if err != nil {
		return out, err
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `SET default_transaction_read_only = on`); err != nil {
		return out, err
	}
	// Games Night bots have no email: their links stay out.
	rows, err := conn.Query(ctx, `
		SELECT a.email::text, b.email::text FROM friendships f
		JOIN users a ON a.id = f.user_a JOIN users b ON b.id = f.user_b
		WHERE a.email IS NOT NULL AND b.email IS NOT NULL`)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var p [2]string
		if err := rows.Scan(&p[0], &p[1]); err != nil {
			return out, err
		}
		out.Friends = append(out.Friends, p)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	rows, err = conn.Query(ctx, `
		SELECT a.email::text, b.email::text, r.created_at FROM friend_requests r
		JOIN users a ON a.id = r.from_id JOIN users b ON b.id = r.to_id
		WHERE r.status = 'pending' AND a.email IS NOT NULL AND b.email IS NOT NULL`)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var r SourceRequest
		if err := rows.Scan(&r.From, &r.To, &r.CreatedAt); err != nil {
			return out, err
		}
		out.Requests = append(out.Requests, r)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	// Only Cotinha has blocks.
	var hasBlocks bool
	if err := conn.QueryRow(ctx, `SELECT to_regclass('request_blocks') IS NOT NULL`).Scan(&hasBlocks); err != nil || !hasBlocks {
		return out, err
	}
	rows, err = conn.Query(ctx, `
		SELECT a.email::text, b.email::text, k.until FROM request_blocks k
		JOIN users a ON a.id = k.blocker_id JOIN users b ON b.id = k.blocked_id
		WHERE k.until > now() AND a.email IS NOT NULL AND b.email IS NOT NULL`)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var b SourceBlock
		if err := rows.Scan(&b.Blocker, &b.Blocked, &b.Until); err != nil {
			return out, err
		}
		out.Blocks = append(out.Blocks, b)
	}
	return out, rows.Err()
}

// mergeFriends prints the plan and, with apply, writes it in one transaction. Rows that
// are already there are skipped, so running it again is safe.
func mergeFriends(ctx context.Context, db *pgxpool.Pool, plan PlannedFriends, apply bool) error {
	fmt.Printf("\n%d friendships, %d pending requests, %d blocks\n", len(plan.Friends), len(plan.Requests), len(plan.Blocks))
	for _, f := range plan.Friends {
		fmt.Printf("  friends   %s  ↔  %s\n", f[0], f[1])
	}
	for _, r := range plan.Requests {
		fmt.Printf("  request   %s  →  %s\n", r.From, r.To)
	}
	for _, b := range plan.Blocks {
		fmt.Printf("  block     %s  ⊘  %s until %s\n", b.Blocker, b.Blocked, b.Until.Format(time.DateTime))
	}
	if !apply {
		return nil
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	idOf := func(email string) (string, error) {
		var id string
		err := tx.QueryRow(ctx, `SELECT id FROM accounts WHERE email = $1`, email).Scan(&id)
		if err != nil {
			return "", fmt.Errorf("account for %s: %w", email, err)
		}
		return id, nil
	}
	added := 0
	for _, f := range plan.Friends {
		x, err := idOf(f[0])
		if err != nil {
			return err
		}
		y, err := idOf(f[1])
		if err != nil {
			return err
		}
		u1, u2 := orderedPair(x, y)
		tag, err := tx.Exec(ctx, `INSERT INTO friendships (account_a, account_b) VALUES ($1, $2) ON CONFLICT DO NOTHING`, u1, u2)
		if err != nil {
			return err
		}
		added += int(tag.RowsAffected())
	}
	requests := 0
	for _, r := range plan.Requests {
		from, err := idOf(r.From)
		if err != nil {
			return err
		}
		to, err := idOf(r.To)
		if err != nil {
			return err
		}
		// Skip it when they became friends here in the meantime.
		tag, err := tx.Exec(ctx, `
			INSERT INTO friend_requests (from_id, to_id, created_at)
			SELECT $1, $2, $3 WHERE NOT EXISTS (
				SELECT 1 FROM friendships WHERE account_a = least($1::uuid, $2::uuid) AND account_b = greatest($1::uuid, $2::uuid))
			ON CONFLICT DO NOTHING`, from, to, r.CreatedAt)
		if err != nil {
			return err
		}
		requests += int(tag.RowsAffected())
	}
	for _, b := range plan.Blocks {
		blocker, err := idOf(b.Blocker)
		if err != nil {
			return err
		}
		blocked, err := idOf(b.Blocked)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO request_blocks (blocker_id, blocked_id, until) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, blocker, blocked, b.Until); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	fmt.Printf("%d friendships and %d requests added.\n", added, requests)
	return nil
}
