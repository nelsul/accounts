package main

import (
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestCodeMailIsDressedAsTheApp(t *testing.T) {
	for id, b := range brands {
		subject, text, html, err := renderCodeMail(id, "482913", "https://accounts.nelsul.com")
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"482913", b.Name, b.Accent, "https://accounts.nelsul.com/mail/" + id + ".png"} {
			if !strings.Contains(html, want) {
				t.Errorf("%s: HTML lacks %q", id, want)
			}
		}
		if !strings.Contains(subject, "482913") || !strings.Contains(subject, b.In) {
			t.Errorf("%s: subject %q", id, subject)
		}
		if !strings.Contains(text, "482913") || !strings.Contains(text, b.In) {
			t.Errorf("%s: text %q", id, text)
		}
		if strings.Contains(html, "ZgotmplZ") {
			t.Errorf("%s: the template dropped an unsafe value", id)
		}
		if _, err := mailAssets.ReadFile("mailassets/" + id + ".png"); err != nil {
			t.Errorf("%s: no logo: %v", id, err)
		}
	}
}

func TestUnknownAppGetsTheNelsulLook(t *testing.T) {
	for _, id := range []string{"", "evil<script>", "outro"} {
		subject, _, html, err := renderCodeMail(id, "000111", "")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(subject, "na sua conta nelsul") || !strings.Contains(html, "/mail/accounts.png") {
			t.Errorf("%q: not the nelsul look: %q", id, subject)
		}
		if strings.Contains(html, "evil") {
			t.Errorf("%q: the app id reached the email", id)
		}
	}
}

func TestMultipartBodyHasTextAndHTML(t *testing.T) {
	body := multipartBody("código 1", "<p>código 2</p>")
	_, params, err := mime.ParseMediaType(body.contentType)
	if err != nil {
		t.Fatal(err)
	}
	mr := multipart.NewReader(strings.NewReader(body.body), params["boundary"])
	var got []string
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(quotedprintable.NewReader(p))
		got = append(got, p.Header.Get("Content-Type")+" "+string(b))
	}
	want := []string{"text/plain; charset=UTF-8 código 1", "text/html; charset=UTF-8 <p>código 2</p>"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("parts = %q", got)
	}
}

func TestMailLogoRoute(t *testing.T) {
	r := chi.NewRouter()
	r.Get("/mail/{name}", handleMailLogo)
	for path, code := range map[string]int{"/mail/cotinha.png": 200, "/mail/nope.png": 404, "/mail/..%2Fmail.go": 404} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != code {
			t.Errorf("%s = %d, want %d", path, w.Code, code)
		}
	}
}
