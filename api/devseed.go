package main

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Test people for local development, the same in every app: Games Night and Cotinha link
// their own local users to them by email. Each has a fixed session, so scripts and curl can
// act as them with the cookie nelsul_session=tok-<handle>.
var devPeople = []struct{ name, handle string }{
	{"Ana", "ana"}, {"Bruno", "bruno"}, {"Carla", "carla"}, {"Davi", "davi"},
	{"Elisa", "elisa"}, {"Fábio", "fabio"}, {"Gabi", "gabi"}, {"Hugo", "hugo"},
	{"Íris", "iris"}, {"João", "joao"}, {"Kika", "kika"}, {"Lia", "lia"},
}

// Ana, Bruno, Carla and Davi are all friends; Elisa has asked Ana; everyone else has no friends yet.
var devFriends = [][2]string{{"ana", "bruno"}, {"ana", "carla"}, {"ana", "davi"}, {"bruno", "carla"}, {"bruno", "davi"}, {"carla", "davi"}}
var devRequests = [][2]string{{"elisa", "ana"}}

// seedDev creates the test people when they are missing. It refuses to run with secure
// cookies, which only production uses, and it only ever touches @example.test addresses.
func seedDev(ctx context.Context, db *pgxpool.Pool, cfg Config) error {
	if cfg.CookieSecure || cfg.CookieDomain != "" {
		return errors.New("DEV_SEED is for local development only")
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	ids := map[string]string{}
	for _, p := range devPeople {
		var id string
		err := tx.QueryRow(ctx, `
			INSERT INTO accounts (email, name, handle) VALUES ($1, $2, $3)
			ON CONFLICT (email) DO UPDATE SET email = EXCLUDED.email
			RETURNING id`, p.handle+"@example.test", p.name, p.handle).Scan(&id)
		if err != nil {
			return err
		}
		ids[p.handle] = id
		if _, err := tx.Exec(ctx, `
			INSERT INTO sessions (token_hash, account_id, expires_at) VALUES ($1, $2, $3)
			ON CONFLICT (token_hash) DO UPDATE SET expires_at = EXCLUDED.expires_at`,
			hashToken("tok-"+p.handle), id, time.Now().AddDate(1, 0, 0)); err != nil {
			return err
		}
	}
	for _, f := range devFriends {
		u1, u2 := orderedPair(ids[f[0]], ids[f[1]])
		if _, err := tx.Exec(ctx, `INSERT INTO friendships (account_a, account_b) VALUES ($1, $2) ON CONFLICT DO NOTHING`, u1, u2); err != nil {
			return err
		}
	}
	for _, r := range devRequests {
		if _, err := tx.Exec(ctx, `
			INSERT INTO friend_requests (from_id, to_id)
			SELECT $1, $2 WHERE NOT EXISTS (
				SELECT 1 FROM friendships WHERE account_a = least($1::uuid, $2::uuid) AND account_b = greatest($1::uuid, $2::uuid))
			ON CONFLICT DO NOTHING`, ids[r[0]], ids[r[1]]); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
