package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSessionToken(t *testing.T) {
	r := httptest.NewRequest("GET", "/api/me", nil)
	if got := sessionToken(r, "nelsul_session"); got != "" {
		t.Fatalf("no session: %q", got)
	}
	r.AddCookie(&http.Cookie{Name: "nelsul_session", Value: "from-cookie"})
	if got := sessionToken(r, "nelsul_session"); got != "from-cookie" {
		t.Fatalf("cookie: %q", got)
	}
	r.Header.Set("Authorization", "Bearer from-app")
	if got := sessionToken(r, "nelsul_session"); got != "from-app" {
		t.Fatalf("bearer wins: %q", got)
	}
}

// The origin rule: pages that aren't allowed can't change data, with or without the cookie;
// native apps (no Origin, no cookie) can.
func TestCorsLetsNativeAppsIn(t *testing.T) {
	a := &App{cfg: Config{SessionCookie: "nelsul_session", AllowedOrigins: []string{"https://cotinha.nelsul.com"}}}
	h := a.cors(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	cases := []struct {
		name   string
		origin string
		cookie bool
		want   int
	}{
		{"allowed page", "https://cotinha.nelsul.com", true, 200},
		{"other page with cookie", "https://evil.nelsul.com", true, 403},
		{"other page without cookie", "https://evil.nelsul.com", false, 403},
		{"opaque origin", "null", false, 403},
		{"native app", "", false, 200},
		{"no origin but the cookie", "", true, 403},
	}
	for _, c := range cases {
		r := httptest.NewRequest("POST", "/api/auth/verify", nil)
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		if c.cookie {
			r.AddCookie(&http.Cookie{Name: "nelsul_session", Value: "x"})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != c.want {
			t.Errorf("%s: got %d, want %d", c.name, rec.Code, c.want)
		}
		if c.origin == "" && rec.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: CORS headers without an Origin", c.name)
		}
	}
}

func TestLookupEmailsCleansTheList(t *testing.T) {
	got := lookupEmails([]string{" Ana@Example.test ", "ana@example.test", "", "bruno@example.test"})
	if len(got) != 2 || got[0] != "ana@example.test" || got[1] != "bruno@example.test" {
		t.Fatalf("got %q", got)
	}
}
