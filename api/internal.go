package main

import (
	"crypto/subtle"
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
