package mailer

import (
	"context"
	"net/smtp"
)

type SMTP struct {
	Host string
	Port string
	User string
	Pass string
	From string
}

func (m SMTP) Send(_ context.Context, to, subject, body string) error {
	msg := "From: " + m.From + "\r\n" +
		"To: " + to + "\r\n" +
		"Subject: " + subject + "\r\n" +
		"\r\n" + body

	var auth smtp.Auth

	if m.User != "" {
		auth = smtp.PlainAuth("", m.User, m.Pass, m.Host)
	}

	return smtp.SendMail(
		m.Host+":"+m.Port,
		auth,
		m.From,
		[]string{to},
		[]byte(msg),
	)
}