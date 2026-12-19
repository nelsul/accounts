// Command accounts is the account service of the nelsul.com apps: one login and one
// profile (name, @, photo) for Cotinha, Games Night and the next ones. It serves the
// public API the apps' pages call from the browser (login, profile, friends) and an
// internal API their servers ask "whose session is this?". It has no page of its own:
// every app shows its own screens. "accounts merge" builds the accounts from the apps'
// users and friendships (merge.go).
package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

type Config struct {
	Addr           string
	DatabaseURL    string
	PublicURL      string
	CookieSecure   bool
	CookieDomain   string
	SessionCookie  string
	InternalAddr   string
	InternalToken  string
	AllowedOrigins []string
	AppHooks       []string
	DevSeed        bool
	AvatarProxy    bool
	SMTPHost       string
	SMTPPort       string
	SMTPUser       string
	SMTPPass       string
	MailFrom       string
	S3Endpoint     string
	S3AccessKey    string
	S3SecretKey    string
	S3Bucket       string
	S3UseSSL       bool
	S3Region       string
	S3CreateBucket bool
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// list splits a comma-separated setting, dropping blanks and trailing slashes.
func list(s string) []string {
	var out []string
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimRight(strings.TrimSpace(v), "/"); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func loadConfig() (Config, error) {
	c := Config{
		Addr:           env("ADDR", ":8080"),
		DatabaseURL:    os.Getenv("DATABASE_URL"),
		PublicURL:      strings.TrimRight(env("PUBLIC_URL", "http://localhost:8092"), "/"),
		CookieSecure:   env("COOKIE_SECURE", "false") == "true",
		CookieDomain:   os.Getenv("COOKIE_DOMAIN"),
		SessionCookie:  env("SESSION_COOKIE", "nelsul_session"),
		InternalAddr:   env("INTERNAL_ADDR", ":8081"),
		InternalToken:  os.Getenv("INTERNAL_TOKEN"),
		AllowedOrigins: list(os.Getenv("ALLOWED_ORIGINS")),
		AppHooks:       list(os.Getenv("APP_HOOKS")),
		DevSeed:        env("DEV_SEED", "false") == "true",
		AvatarProxy:    env("AVATAR_PROXY", "false") == "true",
		SMTPHost:       os.Getenv("SMTP_HOST"),
		SMTPPort:       env("SMTP_PORT", "587"),
		SMTPUser:       os.Getenv("SMTP_USER"),
		SMTPPass:       os.Getenv("SMTP_PASS"),
		MailFrom:       os.Getenv("MAIL_FROM"),
		S3Endpoint:     os.Getenv("S3_ENDPOINT"),
		S3AccessKey:    os.Getenv("S3_ACCESS_KEY"),
		S3SecretKey:    os.Getenv("S3_SECRET_KEY"),
		S3Bucket:       env("S3_BUCKET", "accounts"),
		S3UseSSL:       env("S3_USE_SSL", "true") == "true",
		S3Region:       env("S3_REGION", "auto"),
		S3CreateBucket: env("S3_CREATE_BUCKET", "false") == "true",
	}
	if c.DatabaseURL == "" {
		return c, errors.New("DATABASE_URL is required")
	}
	if c.S3Endpoint == "" || c.S3AccessKey == "" || c.S3SecretKey == "" {
		return c, errors.New("S3_ENDPOINT, S3_ACCESS_KEY and S3_SECRET_KEY are required")
	}
	if c.InternalToken == "" {
		return c, errors.New("INTERNAL_TOKEN is required")
	}
	return c, nil
}

type App struct {
	cfg   Config
	db    *pgxpool.Pool
	store *Storage
	mail  *Mailer
	log   *slog.Logger
}

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	cmd := run
	if len(os.Args) > 1 && os.Args[1] == "merge" {
		cmd = runMerge
	}
	if len(os.Args) > 2 && os.Args[1] == "mail-preview" {
		cmd = func(*slog.Logger) error { return writeMailPreviews(os.Args[2]) }
	}
	if err := cmd(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := connectDB(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := migrate(ctx, db, log); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}

	store, err := NewStorage(ctx, cfg)
	if err != nil {
		return fmt.Errorf("storage: %w", err)
	}
	if cfg.DevSeed {
		if err := seedDev(ctx, db, cfg); err != nil {
			return fmt.Errorf("dev seed: %w", err)
		}
		log.Info("dev seed: test people ready", "sessions", "tok-ana, tok-bruno, ...")
	}

	app := &App{cfg: cfg, db: db, store: store, mail: NewMailer(cfg, log), log: log}
	srv := &http.Server{Addr: cfg.Addr, Handler: app.routes(), ReadHeaderTimeout: 10 * time.Second}
	internal := &http.Server{Addr: cfg.InternalAddr, Handler: app.internalRoutes(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
		_ = internal.Shutdown(shutdown)
	}()
	errs := make(chan error, 2)
	for _, s := range []*http.Server{srv, internal} {
		go func() {
			log.Info("listening", "addr", s.Addr)
			if err := s.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errs <- err
				stop()
				return
			}
			errs <- nil
		}()
	}
	for range 2 {
		if err := <-errs; err != nil {
			return err
		}
	}
	return nil
}

func connectDB(ctx context.Context, url string) (*pgxpool.Pool, error) {
	var lastErr error
	for i := 0; i < 30; i++ {
		db, err := pgxpool.New(ctx, url)
		if err == nil {
			if err = db.Ping(ctx); err == nil {
				return db, nil
			}
			db.Close()
		}
		lastErr = err
		time.Sleep(time.Second)
	}
	return nil, fmt.Errorf("connect to database: %w", lastErr)
}

// migrate applies every embedded migrations/*.sql file not yet recorded, in name order.
func migrate(ctx context.Context, db *pgxpool.Pool, log *slog.Logger) error {
	if _, err := db.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		var exists bool
		if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE name = $1)`, name).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}
		sql, err := migrationsFS.ReadFile("migrations/" + name)
		if err != nil {
			return err
		}
		tx, err := db.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, string(sql)); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("%s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (name) VALUES ($1)`, name); err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		log.Info("migration applied", "name", name)
	}
	return nil
}

func (a *App) routes() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RealIP, middleware.Recoverer)

	r.Get("/avatars/{id}", a.handleAvatar)
	r.Get("/mail/{name}", handleMailLogo)
	r.Route("/api", func(r chi.Router) {
		r.Use(middleware.Logger, a.cors)
		r.Get("/health", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]string{"ok": "true"}) })
		r.Post("/auth/request-code", a.handleRequestCode)
		r.Post("/auth/verify", a.handleVerifyCode)
		r.Post("/auth/logout", a.handleLogout)

		r.Group(func(r chi.Router) {
			r.Use(a.requireAccount)
			r.Get("/me", a.handleMe)
			r.Patch("/me", a.handleUpdateMe)
			r.Post("/me/avatar", a.handleUploadAvatar)
			r.Delete("/me/avatar", a.handleDeleteAvatar)
			r.Get("/handles/available", a.handleHandleAvailable)

			r.Get("/users/search", a.handleSearchUsers)
			r.Get("/users/by-handle/{handle}", a.handleUserByHandle)
			r.Get("/friends", a.handleListFriends)
			r.Delete("/friends/{id}", a.handleRemoveFriend)
			r.Get("/friend-requests", a.handleListRequests)
			r.Post("/friend-requests", a.handleSendRequest)
			r.Post("/friend-requests/{id}/{action}", a.handleRequestAction)
			r.Delete("/request-blocks/{id}", a.handleUnblock)
		})
		r.NotFound(func(w http.ResponseWriter, r *http.Request) { writeError(w, 404, "not found") })
	})
	return r
}
