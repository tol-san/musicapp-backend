package mailer

import (
	_ "embed"
	"html"
	"strings"
)

//go:embed reset.html
var resetHTML string

func PasswordReset(code string) Body {
	return Body{
		Text: "Your code is " + code + ". It expires in 10 minutes.\n\nEnter it in Noise 7 to reset your password. Never share this code.\n\nIf you didn't request a reset, you can ignore this email. Your password hasn't changed.",
		HTML: strings.ReplaceAll(resetHTML, "{{code}}", html.EscapeString(code)),
	}
}
