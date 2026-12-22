package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/bcrypt"

	"musicapp/internal/platform/cache"
	"musicapp/internal/platform/mailer"
	storedb "musicapp/internal/platform/mysqlstore"
)

type signupMailbox struct {
	code string
	err  error
}

func (m *signupMailbox) Send(_ context.Context, _, _ string, body mailer.Body) error {
	m.code = strings.TrimSuffix(strings.Fields(body.Text)[3], ".")
	return m.err
}

// Run against a migrated, disposable MySQL database.
func TestSignup(t *testing.T) {
	url := os.Getenv("SIGNUP_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set SIGNUP_TEST_DATABASE_URL to enable MySQL integration tests")
	}
	ctx := t.Context()
	db, err := storedb.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mail := &signupMailbox{}
	svc := NewService(db, mail, "test")
	if raw := os.Getenv("TEST_REDIS_URL"); raw != "" {
		c, err := cache.Open(ctx, raw)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Client.Close()
		c.Prefix = "signup-test:" + rand.Text() + ":"
		svc.WithCache(c)
	}
	router := chi.NewRouter()
	NewHandler(svc, nil).Routes(router)
	post := func(path string, data map[string]any, status int) map[string]any {
		t.Helper()
		body, _ := json.Marshal(data)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("POST", "/auth/"+path, bytes.NewReader(body)))
		if w.Code != status {
			t.Fatalf("%s returned %d, expected %d", path, w.Code, status)
		}
		var response map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		return response
	}
	email := strings.ToLower(rand.Text()) + "@example.com"
	input := map[string]any{"email": email}
	post("signup/start", map[string]any{"email": "invalid@example"}, 400)
	mail.err = errors.New("550 unverified sender")
	if response := post("signup/start", input, 503); response["error"] != "We couldn't send your verification code. Please try again later." {
		t.Fatal("expected safe delivery error", response)
	}
	mail.err = nil
	post("signup/start", input, 202)
	if len(mail.code) != 4 {
		t.Fatal("expected four digits")
	}
	input["code"] = mail.code
	post("email/verify", input, 401)
	grant := post("signup/verify", input, 200)["grant"]
	post("signup/verify", input, 401)
	form := map[string]any{"grant": grant, "password": "1234567", "display_name": "Tol"}
	post("signup/finish", form, 400)
	form["password"] = "12345678"
	// A second verification can happen before either signup finishes.
	post("signup/start", input, 202)
	input["code"] = mail.code
	secondGrant := post("signup/verify", input, 200)["grant"]
	result := post("signup/finish", form, 201)
	post("signup/finish", form, 401)
	user, err := svc.UserByToken(ctx, result["token"].(string))
	if err != nil || user.Email != email || *user.DisplayName != "Tol" {
		t.Fatal("invalid signup session", err)
	}
	profile := func(method, body string, status int) User {
		t.Helper()
		req := httptest.NewRequest(method, "/me", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+result["token"].(string))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("profile returned %d, want %d", rec.Code, status)
		}
		var u User
		if status == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), &u); err != nil {
				t.Fatal(err)
			}
		}
		return u
	}
	profile("PATCH", `{"email":"new@example.org"}`, 400)
	profile("PATCH", `{"display_name":"  Jay  ","bio":"Music"}`, 200)
	if u := profile("GET", "", 200); u.ID != user.ID || u.Email != email || *u.DisplayName != "Jay" || u.Bio != "Music" || u.AvatarURL != nil {
		t.Fatal("stale or incorrect listener profile")
	}
	if u := profile("PATCH", `{"bio":""}`, 200); u.Bio != "" || *u.DisplayName != "Jay" {
		t.Fatal("partial update failed")
	}
	var hash string
	var news, sharing bool
	if err := db.QueryRow(ctx, "SELECT password_hash,news_opt_in,sharing_opt_in FROM users WHERE id=$1", user.ID).Scan(&hash, &news, &sharing); err != nil {
		t.Fatal(err)
	}
	if news || sharing || bcrypt.CompareHashAndPassword([]byte(hash), []byte("12345678")) != nil {
		t.Fatal("incorrect profile")
	}
	mail.code = ""
	post("signup/start", map[string]any{"email": " " + strings.ToUpper(email) + " "}, 409)
	if mail.code != "" {
		t.Fatal("sent a signup code for an existing account")
	}
	form["grant"] = secondGrant
	post("signup/finish", form, 409)
	post("email/start", input, 202)
	if len(mail.code) != 6 {
		t.Fatal("expected six login digits")
	}
	input["code"] = mail.code
	post("email/verify", input, 200)

	credentials := map[string]any{"email": " " + strings.ToUpper(email) + " ", "password": "12345678"}
	session := post("login", credentials, 200)["token"].(string)
	if u, err := svc.UserByToken(ctx, session); err != nil || u.ID != user.ID {
		t.Fatal("login returned wrong user", err)
	}
	credentials["password"] = "incorrect"
	wrong := post("login", credentials, 401)
	missing := post("login", map[string]any{"email": "missing@example.org", "password": "incorrect"}, 401)
	if wrong["error"] != missing["error"] {
		t.Fatal("login reveals account existence")
	}
	post("password/start", input, 202)
	if svc.cache != nil {
		post("password/start", map[string]any{"email": strings.ToUpper(email)}, 429)
	}
	input["code"] = mail.code
	input["password"] = "new password "
	post("email/verify", input, 401)
	post("password/reset", input, 200)
	post("password/reset", input, 401)
	if _, err := svc.UserByToken(ctx, session); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("old session still active", err)
	}
	credentials["password"] = "12345678"
	post("login", credentials, 401)
	post("login", input, 200)
	for i := 0; i < 10; i++ {
		post("login", credentials, 401)
	}
	post("login", credentials, 429)

	// Use a separate account so earlier signup requests do not consume its hourly quota.
	resetEmail := strings.ToLower(rand.Text()) + "@example.com"
	if _, err := db.Exec(ctx, "INSERT INTO users(email,password_hash,email_verified_at) VALUES($1,$2,now(6))", resetEmail, hash); err != nil {
		t.Fatal(err)
	}
	request := map[string]any{"email": resetEmail}
	oldSession := post("login", map[string]any{"email": resetEmail, "password": "12345678"}, 200)["token"].(string)
	verify := func() string {
		t.Helper()
		// Simulate the cooldown expiring between separate reset flows.
		if c := svc.cache; c != nil {
			keys, err := c.Client.Keys(ctx, c.Prefix+"limit:reset-cooldown:*").Result()
			if err != nil {
				t.Fatal(err)
			}
			if len(keys) > 0 {
				if err := c.Client.Del(ctx, keys...).Err(); err != nil {
					t.Fatal(err)
				}
			}
		}
		post("password/start", request, 202)
		if len(mail.code) != 4 {
			t.Fatal("expected four reset digits")
		}
		post("password/verify", map[string]any{"email": resetEmail, "code": "invalid"}, 401)
		payload := map[string]any{"email": resetEmail, "code": mail.code}
		result := post("password/verify", payload, 200)
		grant, ok := result["grant"].(string)
		if !ok || grant == "" || result["token"] != nil {
			t.Fatal("verification must only issue a reset grant")
		}
		post("password/verify", payload, 401)
		post("signup/finish", map[string]any{"grant": grant, "password": "password", "display_name": "Test"}, 401)
		return grant
	}
	reset := map[string]any{"grant": verify(), "password": "new password"}
	latest := verify()
	post("password/reset", reset, 401)
	reset["grant"] = latest
	if _, err := db.Exec(ctx, "UPDATE login_tokens SET expires_at=now(6)-INTERVAL 1 minute WHERE reset_grant=$1", tokenHash(latest)); err != nil {
		t.Fatal(err)
	}
	post("password/reset", reset, 401)
	reset["grant"] = verify()
	reset["confirm_password"] = "mismatch"
	post("password/reset", reset, 400)
	if _, err := svc.UserByToken(ctx, oldSession); err != nil {
		t.Fatal("session ended before password change")
	}
	reset["confirm_password"] = reset["password"]
	updated := post("password/reset", reset, 200)
	post("password/reset", reset, 401)
	if _, err := svc.UserByToken(ctx, oldSession); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("old session still active")
	}
	if u, err := svc.UserByToken(ctx, updated["token"].(string)); err != nil || u.Email != resetEmail {
		t.Fatal("wrong reset session")
	}
	post("login", map[string]any{"email": resetEmail, "password": "12345678"}, 401)
	post("login", map[string]any{"email": resetEmail, "password": reset["password"]}, 200)

}
