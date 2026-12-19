package main

import (
	"crypto/rand"
	"crypto/tls"
	"log/slog"
	"mime"
	"mime/quotedprintable"
	"net/smtp"
	"strings"
	"time"
)

// Mailer sends the login codes, the only emails the account service sends, as HTML
// dressed as the app that asked (see mail_brand.go) with a plain-text copy. Without
// SMTP_HOST (local dev) it only logs what it would send.
type Mailer struct {
	cfg Config
	log *slog.Logger
}

func NewMailer(cfg Config, log *slog.Logger) *Mailer { return &Mailer{cfg: cfg, log: log} }

// SendCode sends a login code, dressed as the app the person is logging in to (its id, as
// in brands), or as nelsul for an unknown or empty id.
func (m *Mailer) SendCode(to, code, appID string) error {
	if m.cfg.SMTPHost == "" {
		m.log.Info("DEV login code (SMTP not configured)", "email", to, "code", code, "app", brandFor(appID).ID)
		return nil
	}
	subject, text, html, err := renderCodeMail(appID, code, m.cfg.PublicURL)
	if err != nil {
		return err
	}
	return m.deliver(to, subject, multipartBody(text, html))
}

// mailBody is a MIME body and the Content-Type header that goes with it.
type mailBody struct{ contentType, body string }

// multipartBody is a text and an HTML version of one email; mail apps show the HTML one.
func multipartBody(text, html string) mailBody {
	boundary := "nelsul-" + rand.Text()
	var b strings.Builder
	for _, part := range []struct{ typ, content string }{{"text/plain", text}, {"text/html", html}} {
		b.WriteString("--" + boundary + "\r\n")
		b.WriteString("Content-Type: " + part.typ + "; charset=UTF-8\r\n")
		b.WriteString("Content-Transfer-Encoding: quoted-printable\r\n\r\n")
		qp := quotedprintable.NewWriter(&b)
		_, _ = qp.Write([]byte(part.content))
		_ = qp.Close()
		b.WriteString("\r\n")
	}
	b.WriteString("--" + boundary + "--\r\n")
	return mailBody{`multipart/alternative; boundary="` + boundary + `"`, b.String()}
}

// deliver sends one email over SMTP.
func (m *Mailer) deliver(to, subject string, body mailBody) error {
	msg := strings.Join([]string{
		"From: nelsul <" + m.cfg.MailFrom + ">",
		"To: " + to,
		"Subject: " + mime.QEncoding.Encode("utf-8", subject),
		"Date: " + time.Now().Format(time.RFC1123Z),
		"MIME-Version: 1.0",
		"Content-Type: " + body.contentType,
		"",
		body.body,
	}, "\r\n")
	auth := smtp.PlainAuth("", m.cfg.SMTPUser, m.cfg.SMTPPass, m.cfg.SMTPHost)
	addr := m.cfg.SMTPHost + ":" + m.cfg.SMTPPort
	if m.cfg.SMTPPort != "465" {
		// Port 587: STARTTLS, which SendMail negotiates.
		return smtp.SendMail(addr, auth, m.cfg.MailFrom, []string{to}, []byte(msg))
	}
	// Port 465: implicit TLS.
	conn, err := tls.Dial("tcp", addr, &tls.Config{ServerName: m.cfg.SMTPHost})
	if err != nil {
		return err
	}
	c, err := smtp.NewClient(conn, m.cfg.SMTPHost)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.Auth(auth); err != nil {
		return err
	}
	if err := c.Mail(m.cfg.MailFrom); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	wc, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := wc.Write([]byte(msg)); err != nil {
		return err
	}
	if err := wc.Close(); err != nil {
		return err
	}
	return c.Quit()
}
