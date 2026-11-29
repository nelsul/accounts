package main

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// Friends are the same in every app: asking, accepting and removing happen here, and the
// apps are told through hooks (hooks.go).

const requestBlockTTL = 24 * time.Hour

// PublicUser is another person as anyone may see them.
type PublicUser struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Handle    string `json:"handle"`
	AvatarURL string `json:"avatar_url"`
}

func (a *App) publicUser(id, name string, handle, avatar *string) PublicUser {
	return PublicUser{ID: id, Name: name, Handle: deref(handle), AvatarURL: a.avatarURL(id, avatar)}
}

// orderedPair returns the two ids sorted, as stored in friendships.
func orderedPair(x, y string) (string, string) {
	if x < y {
		return x, y
	}
	return y, x
}

func (a *App) areFriends(ctx context.Context, x, y string) (bool, error) {
	u1, u2 := orderedPair(x, y)
	var ok bool
	err := a.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM friendships WHERE account_a = $1 AND account_b = $2)`, u1, u2).Scan(&ok)
	return ok, err
}

// friendsOf lists someone's friends by name.
func (a *App) friendsOf(ctx context.Context, id string) ([]PublicUser, error) {
	rows, err := a.db.Query(ctx, `
		SELECT u.id, u.name, u.handle, u.avatar_key
		FROM friendships f
		JOIN accounts u ON u.id = CASE WHEN f.account_a = $1 THEN f.account_b ELSE f.account_a END
		WHERE f.account_a = $1 OR f.account_b = $1
		ORDER BY lower(u.name)`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PublicUser{}
	for rows.Next() {
		var uid, name string
		var handle, avatar *string
		if err := rows.Scan(&uid, &name, &handle, &avatar); err != nil {
			return nil, err
		}
		out = append(out, a.publicUser(uid, name, handle, avatar))
	}
	return out, rows.Err()
}

func (a *App) handleListFriends(w http.ResponseWriter, r *http.Request) {
	out, err := a.friendsOf(r.Context(), currentAccount(r.Context()))
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	writeJSON(w, 200, out)
}

func pathID(w http.ResponseWriter, r *http.Request, name string) (string, bool) {
	id := chi.URLParam(r, name)
	if !uuidRe.MatchString(id) {
		writeError(w, 404, "Não encontrado.")
		return "", false
	}
	return id, true
}

func (a *App) handleRemoveFriend(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	me := currentAccount(ctx)
	reason, err := a.canUnfriend(ctx, me, id)
	if err != nil {
		a.log.Error("can-unfriend", "err", err)
		writeError(w, 503, "Não deu para conferir com os apps agora. Tente de novo.")
		return
	}
	if reason != "" {
		writeError(w, 409, reason)
		return
	}
	u1, u2 := orderedPair(me, id)
	if _, err := a.db.Exec(ctx, `DELETE FROM friendships WHERE account_a = $1 AND account_b = $2`, u1, u2); err != nil {
		a.serverError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// relation describes how the current person relates to another one.
func (a *App) relation(ctx context.Context, me, other string) (string, error) {
	if me == other {
		return "self", nil
	}
	friends, err := a.areFriends(ctx, me, other)
	if err != nil || friends {
		return "friend", err
	}
	var rel string
	err = a.db.QueryRow(ctx, `
		SELECT CASE WHEN from_id = $1 THEN 'request_sent' ELSE 'request_received' END
		FROM friend_requests WHERE status = 'pending'
		  AND ((from_id = $1 AND to_id = $2) OR (from_id = $2 AND to_id = $1))
		LIMIT 1`, me, other).Scan(&rel)
	if isNoRows(err) {
		return "none", nil
	}
	return rel, err
}

type UserWithRelation struct {
	PublicUser
	Relation string `json:"relation"`
}

func (a *App) handleSearchUsers(w http.ResponseWriter, r *http.Request) {
	q := normalizeHandle(r.URL.Query().Get("q"))
	if len(q) < 2 {
		writeJSON(w, 200, []UserWithRelation{})
		return
	}
	q = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q)
	ctx := r.Context()
	me := currentAccount(ctx)
	rows, err := a.db.Query(ctx, `
		SELECT id, name, handle, avatar_key FROM accounts
		WHERE handle LIKE $1 || '%' AND id <> $2 AND name <> ''
		ORDER BY length(handle), handle LIMIT 10`, q, me)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	defer rows.Close()
	out := []UserWithRelation{}
	for rows.Next() {
		var id, name string
		var handle, avatar *string
		if err := rows.Scan(&id, &name, &handle, &avatar); err != nil {
			a.serverError(w, r, err)
			return
		}
		out = append(out, UserWithRelation{PublicUser: a.publicUser(id, name, handle, avatar)})
	}
	rows.Close()
	for i := range out {
		if out[i].Relation, err = a.relation(ctx, me, out[i].ID); err != nil {
			a.serverError(w, r, err)
			return
		}
	}
	writeJSON(w, 200, out)
}

func (a *App) handleUserByHandle(w http.ResponseWriter, r *http.Request) {
	h := normalizeHandle(chi.URLParam(r, "handle"))
	ctx := r.Context()
	var id, name string
	var handle, avatar *string
	err := a.db.QueryRow(ctx, `SELECT id, name, handle, avatar_key FROM accounts WHERE handle = $1`, h).Scan(&id, &name, &handle, &avatar)
	if isNoRows(err) {
		writeError(w, 404, "Ninguém usa esse @.")
		return
	} else if err != nil {
		a.serverError(w, r, err)
		return
	}
	rel, err := a.relation(ctx, currentAccount(ctx), id)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	writeJSON(w, 200, UserWithRelation{PublicUser: a.publicUser(id, name, handle, avatar), Relation: rel})
}

type RequestOut struct {
	ID        string     `json:"id"`
	User      PublicUser `json:"user"`
	CreatedAt time.Time  `json:"created_at"`
}

type BlockOut struct {
	User  PublicUser `json:"user"`
	Until time.Time  `json:"until"`
}

func (a *App) handleListRequests(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	me := currentAccount(ctx)
	load := func(q string) ([]RequestOut, error) {
		rows, err := a.db.Query(ctx, q, me)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []RequestOut{}
		for rows.Next() {
			var rq RequestOut
			var uid, name string
			var handle, avatar *string
			if err := rows.Scan(&rq.ID, &rq.CreatedAt, &uid, &name, &handle, &avatar); err != nil {
				return nil, err
			}
			rq.User = a.publicUser(uid, name, handle, avatar)
			out = append(out, rq)
		}
		return out, rows.Err()
	}
	incoming, err := load(`SELECT fr.id, fr.created_at, u.id, u.name, u.handle, u.avatar_key
		FROM friend_requests fr JOIN accounts u ON u.id = fr.from_id
		WHERE fr.to_id = $1 AND fr.status = 'pending' ORDER BY fr.created_at DESC`)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	outgoing, err := load(`SELECT fr.id, fr.created_at, u.id, u.name, u.handle, u.avatar_key
		FROM friend_requests fr JOIN accounts u ON u.id = fr.to_id
		WHERE fr.from_id = $1 AND fr.status = 'pending' ORDER BY fr.created_at DESC`)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	rows, err := a.db.Query(ctx, `SELECT b.until, u.id, u.name, u.handle, u.avatar_key
		FROM request_blocks b JOIN accounts u ON u.id = b.blocked_id
		WHERE b.blocker_id = $1 AND b.until > now() ORDER BY b.until`, me)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	defer rows.Close()
	blocks := []BlockOut{}
	for rows.Next() {
		var b BlockOut
		var uid, name string
		var handle, avatar *string
		if err := rows.Scan(&b.Until, &uid, &name, &handle, &avatar); err != nil {
			a.serverError(w, r, err)
			return
		}
		b.User = a.publicUser(uid, name, handle, avatar)
		blocks = append(blocks, b)
	}
	writeJSON(w, 200, map[string]any{"incoming": incoming, "outgoing": outgoing, "blocks": blocks})
}

func (a *App) handleSendRequest(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Handle string `json:"handle"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	me := currentAccount(ctx)
	var to string
	err := a.db.QueryRow(ctx, `SELECT id FROM accounts WHERE handle = $1`, normalizeHandle(in.Handle)).Scan(&to)
	if isNoRows(err) {
		writeError(w, 404, "Ninguém usa esse @.")
		return
	} else if err != nil {
		a.serverError(w, r, err)
		return
	}
	if to == me {
		writeError(w, 400, "Esse é você!")
		return
	}
	rel, err := a.relation(ctx, me, to)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	switch rel {
	case "friend":
		writeError(w, 409, "Vocês já são amigos.")
		return
	case "request_sent":
		writeJSON(w, 200, map[string]string{"relation": "request_sent"})
		return
	case "request_received":
		// They already asked: asking back means accepting.
		var id string
		if err := a.db.QueryRow(ctx, `SELECT id FROM friend_requests WHERE from_id = $1 AND to_id = $2 AND status = 'pending'`, to, me).Scan(&id); err != nil {
			a.serverError(w, r, err)
			return
		}
		if err := a.acceptRequest(ctx, id, me, to); err != nil {
			a.serverError(w, r, err)
			return
		}
		writeJSON(w, 200, map[string]string{"relation": "friend"})
		return
	}
	var blocked bool
	if err := a.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM request_blocks WHERE blocker_id = $1 AND blocked_id = $2 AND until > now())`, to, me).Scan(&blocked); err != nil {
		a.serverError(w, r, err)
		return
	}
	if blocked {
		writeError(w, 429, "Essa pessoa não está recebendo pedidos seus agora. Tente amanhã.")
		return
	}
	tag, err := a.db.Exec(ctx, `INSERT INTO friend_requests (from_id, to_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, me, to)
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if tag.RowsAffected() > 0 {
		a.emit("friend_request", me, to)
	}
	writeJSON(w, 200, map[string]string{"relation": "request_sent"})
}

func (a *App) acceptRequest(ctx context.Context, id, me, from string) error {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE friend_requests SET status = 'accepted', responded_at = now() WHERE id = $1`, id); err != nil {
		return err
	}
	// Close a crossed request in the other direction too.
	if _, err := tx.Exec(ctx, `UPDATE friend_requests SET status = 'accepted', responded_at = now()
		WHERE from_id = $1 AND to_id = $2 AND status = 'pending'`, me, from); err != nil {
		return err
	}
	u1, u2 := orderedPair(me, from)
	if _, err := tx.Exec(ctx, `INSERT INTO friendships (account_a, account_b) VALUES ($1, $2) ON CONFLICT DO NOTHING`, u1, u2); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	a.emit("friend_accepted", me, from)
	return nil
}

func (a *App) handleRequestAction(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	action := chi.URLParam(r, "action")
	ctx := r.Context()
	me := currentAccount(ctx)
	var from, to string
	err := a.db.QueryRow(ctx, `SELECT from_id, to_id FROM friend_requests WHERE id = $1 AND status = 'pending'`, id).Scan(&from, &to)
	if isNoRows(err) {
		writeError(w, 404, "Esse pedido não existe mais.")
		return
	} else if err != nil {
		a.serverError(w, r, err)
		return
	}
	switch {
	case action == "cancel" && from == me:
		_, err = a.db.Exec(ctx, `UPDATE friend_requests SET status = 'cancelled', responded_at = now() WHERE id = $1`, id)
	case action == "accept" && to == me:
		err = a.acceptRequest(ctx, id, me, from)
	case action == "decline" && to == me:
		_, err = a.db.Exec(ctx, `UPDATE friend_requests SET status = 'declined', responded_at = now() WHERE id = $1`, id)
	case action == "block" && to == me:
		_, err = a.db.Exec(ctx, `UPDATE friend_requests SET status = 'declined', responded_at = now() WHERE id = $1`, id)
		if err == nil {
			_, err = a.db.Exec(ctx, `INSERT INTO request_blocks (blocker_id, blocked_id, until) VALUES ($1, $2, $3)
				ON CONFLICT (blocker_id, blocked_id) DO UPDATE SET until = EXCLUDED.until`, me, from, time.Now().Add(requestBlockTTL))
		}
	default:
		writeError(w, 404, "Não encontrado.")
		return
	}
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) handleUnblock(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if _, err := a.db.Exec(r.Context(), `DELETE FROM request_blocks WHERE blocker_id = $1 AND blocked_id = $2`, currentAccount(r.Context()), id); err != nil {
		a.serverError(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
