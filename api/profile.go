package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Account is a person as they see themselves and as the apps' servers see them.
type Account struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	Handle    string    `json:"handle"`
	AvatarURL string    `json:"avatar_url"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (a *App) loadMe(ctx context.Context, id string) (Account, error) {
	var m Account
	var handle, avatar *string
	err := a.db.QueryRow(ctx, `SELECT id, email, name, handle, avatar_key, updated_at FROM accounts WHERE id = $1`, id).
		Scan(&m.ID, &m.Email, &m.Name, &handle, &avatar, &m.UpdatedAt)
	if err != nil {
		return m, err
	}
	m.Handle = deref(handle)
	m.AvatarURL = a.avatarURL(m.ID, avatar)
	return m, nil
}

// avatarURL is a stable public address for a photo: /avatars/{id} redirects to the picture
// in the bucket. The key goes in the query so a new photo is a new URL for caches.
func (a *App) avatarURL(id string, key *string) string {
	if key == nil || *key == "" {
		return ""
	}
	k := *key
	if i := strings.LastIndex(k, "/"); i >= 0 {
		k = k[i+1:]
	}
	return a.cfg.PublicURL + "/avatars/" + id + "?v=" + strings.TrimSuffix(k, "."+extOf(k))
}

func extOf(name string) string {
	if i := strings.LastIndex(name, "."); i >= 0 {
		return name[i+1:]
	}
	return ""
}

func (a *App) handleMe(w http.ResponseWriter, r *http.Request) {
	me, err := a.loadMe(r.Context(), currentAccount(r.Context()))
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	writeJSON(w, 200, me)
}

var handleRe = regexp.MustCompile(`^[a-z0-9._]{3,20}$`)

func normalizeHandle(s string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(s), "@"))
}

func (a *App) handleUpdateMe(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name   *string `json:"name"`
		Handle *string `json:"handle"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	id := currentAccount(ctx)
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" || utf8.RuneCountInString(name) > 40 {
			writeError(w, 400, "Digite um nome de até 40 letras.")
			return
		}
		if _, err := a.db.Exec(ctx, `UPDATE accounts SET name = $1, updated_at = now() WHERE id = $2`, name, id); err != nil {
			a.serverError(w, r, err)
			return
		}
	}
	if in.Handle != nil {
		h := normalizeHandle(*in.Handle)
		if !handleRe.MatchString(h) {
			writeError(w, 400, "O @ precisa ter de 3 a 20 caracteres: letras minúsculas, números, ponto ou _.")
			return
		}
		if _, err := a.db.Exec(ctx, `UPDATE accounts SET handle = $1, updated_at = now() WHERE id = $2`, h, id); err != nil {
			// The unique index decides when two people pick the same @.
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				writeError(w, 409, "Esse @ já está em uso.")
				return
			}
			a.serverError(w, r, err)
			return
		}
	}
	a.handleMe(w, r)
}

// handleHandleAvailable lets the profile form check a @ while it is typed.
func (a *App) handleHandleAvailable(w http.ResponseWriter, r *http.Request) {
	h := normalizeHandle(r.URL.Query().Get("handle"))
	if !handleRe.MatchString(h) {
		writeJSON(w, 200, map[string]any{"handle": h, "valid": false, "available": false})
		return
	}
	var takenBy *string
	err := a.db.QueryRow(r.Context(), `SELECT id FROM accounts WHERE handle = $1`, h).Scan(&takenBy)
	if err != nil && !isNoRows(err) {
		a.serverError(w, r, err)
		return
	}
	available := takenBy == nil || *takenBy == currentAccount(r.Context())
	writeJSON(w, 200, map[string]any{"handle": h, "valid": true, "available": available})
}

func (a *App) handleUploadAvatar(w http.ResponseWriter, r *http.Request) {
	data, ctype, ext, ok := readImage(w, r, avatarSide)
	if !ok {
		return
	}
	ctx := r.Context()
	id := currentAccount(ctx)
	key, err := a.store.Put(ctx, "avatars/"+id, ext, ctype, data)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	var old *string
	if err := a.db.QueryRow(ctx, `SELECT avatar_key FROM accounts WHERE id = $1`, id).Scan(&old); err != nil {
		a.serverError(w, r, err)
		return
	}
	if _, err := a.db.Exec(ctx, `UPDATE accounts SET avatar_key = $1, updated_at = now() WHERE id = $2`, key, id); err != nil {
		a.serverError(w, r, err)
		return
	}
	if old != nil {
		a.store.Delete(ctx, *old)
	}
	a.handleMe(w, r)
}

func (a *App) handleDeleteAvatar(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := currentAccount(ctx)
	var old *string
	if err := a.db.QueryRow(ctx, `UPDATE accounts u SET avatar_key = NULL, updated_at = now() FROM accounts o
		WHERE u.id = o.id AND u.id = $1 RETURNING o.avatar_key`, id).Scan(&old); err != nil {
		a.serverError(w, r, err)
		return
	}
	if deref(old) != "" {
		a.store.Delete(ctx, *old)
	}
	a.handleMe(w, r)
}

// handleAvatar sends anyone to a person's photo. Photos are shown next to names in every
// app, so they are public to whoever has the account id.
func (a *App) handleAvatar(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	var key *string
	err := a.db.QueryRow(r.Context(), `SELECT avatar_key FROM accounts WHERE id = $1`, id).Scan(&key)
	if isNoRows(err) || (err == nil && deref(key) == "") {
		http.NotFound(w, r)
		return
	} else if err != nil {
		a.serverError(w, r, err)
		return
	}
	if a.cfg.AvatarProxy {
		a.streamAvatar(w, r, *key)
		return
	}
	u := a.store.URL(r.Context(), key)
	if u == "" {
		http.NotFound(w, r)
		return
	}
	// The signed URL lasts 6 hours; caches may keep the redirect for less than that.
	w.Header().Set("Cache-Control", "public, max-age=3600")
	http.Redirect(w, r, u, http.StatusFound)
}

// streamAvatar sends the photo itself. Local development uses it: there the bucket is a
// container the browser can't reach, so a redirect to it would not load.
func (a *App) streamAvatar(w http.ResponseWriter, r *http.Request, key string) {
	obj, err := a.store.Get(r.Context(), key)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer obj.Close()
	info, err := obj.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", info.ContentType)
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = io.Copy(w, obj)
}
