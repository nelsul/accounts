package main

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-chi/chi/v5"
)

// Brand is how one app's emails look: its name, colors and logo. Each app that logs in
// through accounts sends its id in request-code, and the code email comes dressed as that
// app. Only these ids, so a request can't make the email say anything else.
type Brand struct {
	ID   string
	Name string
	// In is the name with its Portuguese preposition: "no Cotinha", "na sua conta nelsul".
	In string
	// Scheme is "dark" or "light", for the color-scheme meta, so mail apps don't invert it.
	Scheme string

	Page, Card, Line, Text, Muted, Accent, AccentInk, CodeBg string
	// Band is an optional CSS gradient for the bar at the top of the card.
	Band template.CSS
}

// accountsBrand is used when the app is not known, and in every email's footer.
var accountsBrand = Brand{
	ID: "accounts", Name: "nelsul", In: "na sua conta nelsul", Scheme: "dark",
	Page: "#0c0b18", Card: "#17152b", Line: "#2c2950", Text: "#f4f3ff", Muted: "#a7a4c9",
	Accent: "#8b84ff", AccentInk: "#0c0b18", CodeBg: "#1f1c3d",
	Band: "linear-gradient(90deg,#7ee0b0 0%,#7ee0b0 25%,#c6f432 25%,#c6f432 50%,#e5383b 50%,#e5383b 75%,#f2845c 75%,#f2845c 100%)",
}

var brands = map[string]Brand{
	"cotinha": {
		ID: "cotinha", Name: "Cotinha", In: "no Cotinha", Scheme: "dark",
		Page: "#0b0f0d", Card: "#151b18", Line: "#243029", Text: "#f1f5f2", Muted: "#9aa8a0",
		Accent: "#c6f432", AccentInk: "#0b0f0d", CodeBg: "#1f2a10",
	},
	"gamesnight": {
		ID: "gamesnight", Name: "Games Night", In: "no Games Night", Scheme: "dark",
		Page: "#141414", Card: "#1f1f1f", Line: "#333333", Text: "#ffffff", Muted: "#b3b3b3",
		Accent: "#e5383b", AccentInk: "#ffffff", CodeBg: "#2a1415",
	},
	"albums": {
		ID: "albums", Name: "Albums", In: "no Albums", Scheme: "dark",
		Page: "#0b0b10", Card: "#17151f", Line: "#2e2a3d", Text: "#f5f5f7", Muted: "#a9b4c6",
		Accent: "#ffd36e", AccentInk: "#3a2a00", CodeBg: "#241f33",
		Band: "linear-gradient(90deg,#2a1a4a 0%,#5c2a6e 35%,#e8735a 75%,#ffc874 100%)",
	},
	"easylife": {
		ID: "easylife", Name: "EasyLife", In: "no EasyLife", Scheme: "light",
		Page: "#e8f4ee", Card: "#ffffff", Line: "#d3e6dc", Text: "#16302a", Muted: "#5b7068",
		Accent: "#2b5f8c", AccentInk: "#ffffff", CodeBg: "#eef5fb",
	},
}

// brandFor is the brand of an app id, or accounts' own for an unknown id.
func brandFor(id string) Brand {
	if b, ok := brands[id]; ok {
		return b
	}
	return accountsBrand
}

// appList is "o Cotinha, o Games Night, o Albums e o EasyLife", for the footer.
func appList() string {
	order := []string{"cotinha", "gamesnight", "albums", "easylife"}
	names := make([]string, len(order))
	for i, id := range order {
		names[i] = brands[id].Name
	}
	return strings.Join(names[:len(names)-1], ", ") + " e " + names[len(names)-1]
}

//go:embed mailassets/*.png
var mailAssets embed.FS

// handleMailLogo serves the logos the emails show: /mail/{id}.png.
func handleMailLogo(w http.ResponseWriter, r *http.Request) {
	b, err := mailAssets.ReadFile("mailassets/" + chi.URLParam(r, "name"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=604800")
	_, _ = w.Write(b)
}

type codeMail struct {
	Brand    Brand
	Code     string
	Minutes  int
	LogoURL  string
	FootLogo string
	Apps     string
}

// renderCodeMail builds the login code email for an app: subject, plain text and HTML.
// logoBase is where /mail/{id}.png is served (PUBLIC_URL).
func renderCodeMail(appID, code, logoBase string) (subject, text, html string, err error) {
	b := brandFor(appID)
	m := codeMail{
		Brand: b, Code: code, Minutes: int(codeTTL.Minutes()),
		LogoURL: logoBase + "/mail/" + b.ID + ".png", FootLogo: logoBase + "/mail/accounts.png",
		Apps: appList(),
	}
	subject = fmt.Sprintf("%s é seu código para entrar %s", code, b.In)
	text = fmt.Sprintf("Olá!\r\n\r\nSeu código para entrar %s é:\r\n\r\n    %s\r\n\r\n"+
		"Ele vale por %d minutos. A mesma conta nelsul funciona no %s.\r\n\r\n"+
		"Se não foi você que pediu, é só ignorar este e-mail: ninguém entra sem o código.\r\n",
		b.In, code, m.Minutes, m.Apps)
	var buf bytes.Buffer
	if err = codeMailTmpl.Execute(&buf, m); err != nil {
		return "", "", "", err
	}
	return subject, text, buf.String(), nil
}

// The email is tables and inline styles, so Gmail, Outlook and Apple Mail all show it the same.
var codeMailTmpl = template.Must(template.New("code").Parse(`<!DOCTYPE html>
<html lang="pt-BR">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="{{.Brand.Scheme}}">
<meta name="supported-color-schemes" content="{{.Brand.Scheme}}">
<title>Seu código para entrar {{.Brand.In}}</title>
</head>
<body style="margin:0;padding:0;background:{{.Brand.Page}};">
<div style="display:none;max-height:0;overflow:hidden;opacity:0;">Seu código é {{.Code}}. Ele vale por {{.Minutes}} minutos.</div>
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="{{.Brand.Page}}" style="background:{{.Brand.Page}};">
<tr><td align="center" style="padding:40px 16px;">
  <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="max-width:480px;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;">
    <tr><td align="center" style="padding:0 0 24px;">
      <table role="presentation" cellpadding="0" cellspacing="0" border="0"><tr>
        <td style="padding-right:12px;"><img src="{{.LogoURL}}" width="44" height="44" alt="" style="display:block;border:0;border-radius:11px;"></td>
        <td style="font-size:22px;font-weight:700;letter-spacing:-0.3px;color:{{.Brand.Text}};">{{.Brand.Name}}</td>
      </tr></table>
    </td></tr>
    <tr><td bgcolor="{{.Brand.Card}}" style="background:{{.Brand.Card}};border:1px solid {{.Brand.Line}};border-radius:20px;overflow:hidden;">
      <table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0">
        <tr><td style="padding:32px 32px 8px;">
          <div style="width:56px;height:6px;line-height:6px;font-size:0;border-radius:3px;margin:0 0 22px;background:{{.Brand.Accent}};{{if .Brand.Band}}background-image:{{.Brand.Band}};{{end}}">&nbsp;</div>
          <h1 style="margin:0 0 10px;font-size:24px;line-height:1.25;font-weight:700;color:{{.Brand.Text}};">Seu código para entrar</h1>
          <p style="margin:0;font-size:16px;line-height:1.5;color:{{.Brand.Muted}};">Digite este código {{.Brand.In}} para continuar.</p>
        </td></tr>
        <tr><td align="center" style="padding:24px 32px;">
          <div style="display:inline-block;padding:18px 18px 18px 28px;border-radius:16px;background:{{.Brand.CodeBg}};border:2px solid {{.Brand.Accent}};font-family:'SF Mono',SFMono-Regular,Menlo,Consolas,'Courier New',monospace;font-size:38px;line-height:1;font-weight:700;letter-spacing:10px;color:{{.Brand.Text}};">{{.Code}}</div>
        </td></tr>
        <tr><td style="padding:0 32px 32px;">
          <p style="margin:0 0 6px;font-size:14px;line-height:1.5;color:{{.Brand.Muted}};">
            <span style="display:inline-block;width:8px;height:8px;border-radius:4px;background:{{.Brand.Accent}};margin-right:6px;"></span>Vale por {{.Minutes}} minutos e só funciona uma vez.
          </p>
          <p style="margin:0;font-size:14px;line-height:1.5;color:{{.Brand.Muted}};">Se não foi você que pediu, é só ignorar este e-mail: ninguém entra sem o código.</p>
        </td></tr>
      </table>
    </td></tr>
    <tr><td align="center" style="padding:28px 16px 0;">
      <table role="presentation" cellpadding="0" cellspacing="0" border="0"><tr>
        <td style="padding-right:10px;vertical-align:middle;"><img src="{{.FootLogo}}" width="24" height="24" alt="" style="display:block;border:0;border-radius:6px;"></td>
        <td style="font-size:13px;line-height:1.4;color:{{.Brand.Muted}};vertical-align:middle;"><strong style="color:{{.Brand.Text}};">Conta nelsul</strong> · a mesma conta entra no {{.Apps}}.</td>
      </tr></table>
    </td></tr>
  </table>
</td></tr>
</table>
</body>
</html>
`))

// writeMailPreviews writes the code email of every app as HTML into dir, with the logos
// next to them, to look at in a browser: `accounts mail-preview <dir>`.
func writeMailPreviews(dir string) error {
	if err := os.MkdirAll(filepath.Join(dir, "mail"), 0o755); err != nil {
		return err
	}
	ids := []string{"accounts", "cotinha", "gamesnight", "albums", "easylife"}
	for _, id := range ids {
		logo, err := mailAssets.ReadFile("mailassets/" + id + ".png")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "mail", id+".png"), logo, 0o644); err != nil {
			return err
		}
		_, _, html, err := renderCodeMail(id, "482913", ".")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, id+".html"), []byte(html), 0o644); err != nil {
			return err
		}
	}
	return nil
}
