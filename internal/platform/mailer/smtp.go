package mailer

import (
	"bytes"
	"context"
	"fmt"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/smtp"
	"net/textproto"
)

type SMTP struct {
	Host string
	Port string
	User string
	Pass string
	From string
}

func (m SMTP) Send(ctx context.Context, to, subject string, body Body) error {
	sender, err := mail.ParseAddress(m.From)
	if err != nil {
		return err
	}

	msg, err := message(sender.String(), to, subject, body)
	if err != nil {
		return err
	}

	var auth smtp.Auth

	if m.User != "" {
		auth = smtp.PlainAuth("", m.User, m.Pass, m.Host)
	}

	return smtp.SendMail(
		m.Host+":"+m.Port,
		auth,
		sender.Address,
		[]string{to},
		msg,
	)
}
func message(from, to, subject string, body Body) ([]byte, error) {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\n", from, to, subject)
	if body.HTML == "" {
		fmt.Fprintf(&buf, "Content-Type: text/plain; charset=utf-8\r\n\r\n%s", body.Text)
		return buf.Bytes(), nil
	}
	writer := multipart.NewWriter(&buf)
	fmt.Fprintf(&buf, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", writer.Boundary())
	for _, part := range []struct{ kind, content string }{{"plain", body.Text}, {"html", body.HTML}} {
		header := textproto.MIMEHeader{}
		header.Set("Content-Type", "text/"+part.kind+"; charset=utf-8")
		header.Set("Content-Transfer-Encoding", "quoted-printable")
		dst, err := writer.CreatePart(header)
		if err != nil {
			return nil, err
		}
		q := quotedprintable.NewWriter(dst)
		if _, err := q.Write([]byte(part.content)); err != nil {
			return nil, err
		}
		if err := q.Close(); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
