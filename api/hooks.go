package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// Apps that use accounts can react to friendships. Each base URL in APP_HOOKS (for example
// http://cotinha-app:8081) answers two internal calls, with the same INTERNAL_TOKEN:
//
//	POST {base}/internal/accounts/events        {"type", "from", "to", "at"}
//	GET  {base}/internal/accounts/can-unfriend?a=<id>&b=<id>   → {"ok": bool, "reason": "..."}
//
// Events are "friend_request" and "friend_accepted" (from asked or accepted, to is the other
// person), so an app can notify people its own way. can-unfriend lets an app keep two
// people friends while something is open between them (Cotinha: a debt).

var hookClient = &http.Client{Timeout: 5 * time.Second}

type Event struct {
	Type string    `json:"type"`
	From string    `json:"from"`
	To   string    `json:"to"`
	At   time.Time `json:"at"`
}

// emit tells every app about an event, in the background. Apps that miss one only miss a
// notification; the friendship itself lives here.
func (a *App) emit(typ, from, to string) {
	if len(a.cfg.AppHooks) == 0 {
		return
	}
	body, _ := json.Marshal(Event{Type: typ, From: from, To: to, At: time.Now()})
	for _, base := range a.cfg.AppHooks {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/internal/accounts/events", bytes.NewReader(body))
			if err != nil {
				return
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+a.cfg.InternalToken)
			res, err := hookClient.Do(req)
			if err != nil {
				a.log.Warn("app hook failed", "app", base, "event", typ, "err", err)
				return
			}
			res.Body.Close()
			if res.StatusCode >= 300 {
				a.log.Warn("app hook refused", "app", base, "event", typ, "status", res.StatusCode)
			}
		}()
	}
}

// canUnfriend asks every app whether x and y may stop being friends. It returns the first
// reason an app gives to keep them friends, or "" when all agree. An app that can't
// answer keeps them friends too: removing is the step that can't be taken back.
func (a *App) canUnfriend(ctx context.Context, x, y string) (string, error) {
	for _, base := range a.cfg.AppHooks {
		q := url.Values{"a": {x}, "b": {y}}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/internal/accounts/can-unfriend?"+q.Encode(), nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("Authorization", "Bearer "+a.cfg.InternalToken)
		res, err := hookClient.Do(req)
		if err != nil {
			return "", fmt.Errorf("ask %s: %w", base, err)
		}
		var out struct {
			OK     bool   `json:"ok"`
			Reason string `json:"reason"`
		}
		err = json.NewDecoder(res.Body).Decode(&out)
		res.Body.Close()
		if err != nil || res.StatusCode != http.StatusOK {
			return "", fmt.Errorf("ask %s: status %d: %v", base, res.StatusCode, err)
		}
		if !out.OK {
			if out.Reason == "" {
				out.Reason = "Um dos apps ainda precisa dessa amizade."
			}
			return out.Reason, nil
		}
	}
	return "", nil
}
