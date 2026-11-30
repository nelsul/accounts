package main

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// The internal API answers the other apps: "whose session is this?". It listens on its own
// address (INTERNAL_ADDR), reachable only on the Docker network the apps share, and every
// call also carries INTERNAL_TOKEN.
func (a *App) internalRoutes() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer, a.requireInternalToken)
	r.Get("/internal/session", a.handleInternalSession)
	r.Post("/internal/accounts/lookup", a.handleInternalLookup)
	r.Get("/internal/accounts/{id}", a.handleInternalAccount)
	r.Get("/internal/accounts/{id}/friends", a.handleInternalFriends)
	r.Get("/internal/friends", a.handleInternalAreFriends)
	return r
}

func (a *App) requireInternalToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if a.cfg.InternalToken == "" || subtle.ConstantTimeCompare([]byte(got), []byte(a.cfg.InternalToken)) != 1 {
			writeError(w, 401, "unauthorized")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// handleInternalSession takes the session token an app got in the cookie (X-Session-Token)
// and answers with the account, or 401 when the session is unknown or expired.
func (a *App) handleInternalSession(w http.ResponseWriter, r *http.Request) {
	id, err := a.sessionAccount(r.Context(), r.Header.Get("X-Session-Token"))
	if err != nil {
		a.serverError(w, r, err)
		return
	} else if id == "" {
		writeError(w, 401, "no session")
		return
	}
	me, err := a.loadMe(r.Context(), id)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	writeJSON(w, 200, me)
}

func (a *App) handleInternalAccount(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeError(w, 404, "not found")
		return
	}
	me, err := a.loadMe(r.Context(), id)
	if isNoRows(err) {
		writeError(w, 404, "not found")
		return
	} else if err != nil {
		a.serverError(w, r, err)
		return
	}
	writeJSON(w, 200, me)
}

// handleInternalFriends lists someone's friends as whole accounts (email and updated_at
// included), so an app can link or create its own row for each of them.
func (a *App) handleInternalFriends(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeError(w, 404, "not found")
		return
	}
	ctx := r.Context()
	rows, err := a.db.Query(ctx, `
		SELECT u.id FROM friendships f
		JOIN accounts u ON u.id = CASE WHEN f.account_a = $1 THEN f.account_b ELSE f.account_a END
		WHERE f.account_a = $1 OR f.account_b = $1
		ORDER BY lower(u.name)`, id)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	var ids []string
	for rows.Next() {
		var fid string
		if err := rows.Scan(&fid); err != nil {
			rows.Close()
			a.serverError(w, r, err)
			return
		}
		ids = append(ids, fid)
	}
	rows.Close()
	out := []Account{}
	for _, fid := range ids {
		acc, err := a.loadMe(ctx, fid)
		if err != nil {
			a.serverError(w, r, err)
			return
		}
		out = append(out, acc)
	}
	writeJSON(w, 200, out)
}

// handleInternalAreFriends answers ?a=<id>&b=<id> with {"friends": bool}, for app rules
// such as "only friends split a cotinha".
func (a *App) handleInternalAreFriends(w http.ResponseWriter, r *http.Request) {
	x, y := r.URL.Query().Get("a"), r.URL.Query().Get("b")
	if !uuidRe.MatchString(x) || !uuidRe.MatchString(y) {
		writeError(w, 400, "a and b must be account ids")
		return
	}
	ok, err := a.areFriends(r.Context(), x, y)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"friends": ok})
}

// maxLookup is the most emails one lookup takes.
const maxLookup = 500

// lookupEmails cleans the emails asked for: trimmed, lowercase, without blanks and repeats.
func lookupEmails(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, e := range in {
		e = strings.ToLower(strings.TrimSpace(e))
		if e != "" && !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	return out
}

// handleInternalLookup finds accounts by email, for an app bringing in people it already
// knows by email (Albums importing Viagem). The emails go in the body, not the URL, so they
// stay out of logs. Emails without an account are simply left out of the answer.
func (a *App) handleInternalLookup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Emails []string `json:"emails"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		writeError(w, 400, "bad request")
		return
	}
	emails := lookupEmails(in.Emails)
	if len(emails) > maxLookup {
		writeError(w, 400, "too many emails")
		return
	}
	rows, err := a.db.Query(r.Context(), `SELECT id FROM accounts WHERE email = ANY($1::citext[])`, emails)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			a.serverError(w, r, err)
			return
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		a.serverError(w, r, err)
		return
	}
	out := []Account{}
	for _, id := range ids {
		m, err := a.loadMe(r.Context(), id)
		if err != nil {
			a.serverError(w, r, err)
			return
		}
		out = append(out, m)
	}
	writeJSON(w, 200, out)
}
