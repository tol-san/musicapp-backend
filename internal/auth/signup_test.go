package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

type signupMailbox struct{ code string }

func (m *signupMailbox) Send(_ context.Context, _, _, body string) error {
	m.code = strings.TrimSuffix(strings.Fields(body)[3], ".")
	return nil
}

// Run against a migrated, disposable PostgreSQL database.
func TestSignup(t *testing.T) {
	url := os.Getenv("SIGNUP_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set SIGNUP_TEST_DATABASE_URL to enable PostgreSQL integration tests")
	}
	ctx := t.Context()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mail := &signupMailbox{}
	svc := NewService(db, mail, "test")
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
	post("signup/start", input, 202)
	if len(mail.code) != 4 {
		t.Fatal("expected four digits")
	}
	input["code"] = mail.code
	post("email/verify", input, 401)
	grant := post("signup/verify", input, 200)["grant"]
	post("signup/verify", input, 401)
	form := map[string]any{"grant": grant, "password": "test password", "display_name": "Tol", "news_opt_in": true}
	result := post("signup/finish", form, 201)
	post("signup/finish", form, 401)
	user, err := svc.UserByToken(ctx, result["token"].(string))
	if err != nil || user.Email != email || *user.DisplayName != "Tol" {
		t.Fatal("invalid signup session", err)
	}
	var hash string
	var news, sharing bool
	if err := db.QueryRow(ctx, "SELECT password_hash,news_opt_in,sharing_opt_in FROM users WHERE id=$1", user.ID).Scan(&hash, &news, &sharing); err != nil {
		t.Fatal(err)
	}
	if !news || sharing || bcrypt.CompareHashAndPassword([]byte(hash), []byte("test password")) != nil {
		t.Fatal("incorrect profile")
	}
	post("signup/start", input, 202)
	input["code"] = mail.code
	form["grant"] = post("signup/verify", input, 200)["grant"]
	post("signup/finish", form, 409)
	post("email/start", input, 202)
	if len(mail.code) != 6 {
		t.Fatal("expected six login digits")
	}
	input["code"] = mail.code
	post("email/verify", input, 200)
}
