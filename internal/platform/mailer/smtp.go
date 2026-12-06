package mailer

import (
	"context"
	"net/mail"
	"net/smtp"
)

type SMTP struct {
	Host string
	Port string
	User string
	Pass string
	From string
}

func (m SMTP) Send(ctx context.Context, to, subject, body string) error {
	sender, err := mail.ParseAddress(m.From)
	if err != nil {
		return err
	}

	msg := "From: " + sender.String() + "\r\n" +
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
		sender.Address,
		[]string{to},
		[]byte(msg),
	)
}