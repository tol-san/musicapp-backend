package mailer

import (
	"context"
	"net/smtp"
)

type SMTP struct{ Host, Port, User, Pass, From string }

func (m SMTP) Send(_ context.Context, to, subject, body string) error {
	msg := "From: " + m.From + "\r\nTo: " + to +
		"\r\nSubject: " + subject + "\r\n\r\n" + body
	var auth smtp.Auth
	if m.User != "" {
		auth = smtp.PlainAuth("", m.User, m.Pass, m.Host)
	}
	return smtp.SendMail(m.Host+":"+m.Port, auth, m.From, []string{to}, []byte(msg))
}