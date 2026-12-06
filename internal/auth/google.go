package auth

import (
	"context"
	"errors"

	"github.com/coreos/go-oidc/v3/oidc"
)

type GoogleVerifier struct {
	v         *oidc.IDTokenVerifier
	audiences map[string]bool
}

type ProviderClaims struct {
	Sub           string
	Email         string
	EmailVerified bool
	Name          string
}

func NewGoogleVerifier(ctx context.Context, audiences []string) (*GoogleVerifier, error) {
	p, err := oidc.NewProvider(ctx, "https://accounts.google.com")
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, a := range audiences {
		set[a] = true
	}
	// we check aud ourselves because we accept several client IDs
	return &GoogleVerifier{v: p.Verifier(&oidc.Config{SkipClientIDCheck: true}), audiences: set}, nil
}

func (g *GoogleVerifier) Verify(ctx context.Context, raw string) (*ProviderClaims, error) {
	t, err := g.v.Verify(ctx, raw) // checks signature, issuer, expiry
	if err != nil {
		return nil, err
	}
	ok := false
	for _, a := range t.Audience {
		if g.audiences[a] {
			ok = true
		}
	}
	if !ok {
		return nil, errors.New("unexpected audience")
	}
	var c struct {
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
		Name          string `json:"name"`
	}
	if err := t.Claims(&c); err != nil {
		return nil, err
	}
	return &ProviderClaims{Sub: t.Subject, Email: c.Email, EmailVerified: c.EmailVerified, Name: c.Name}, nil
}
