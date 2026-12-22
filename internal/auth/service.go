package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strings"

	"musicapp/internal/platform/cache"
	"musicapp/internal/platform/mailer"
	storedb "musicapp/internal/platform/mysqlstore"
)

var (
	ErrEmailTaken    = errors.New("This account already exists. Please log in.")
	ErrEmailDelivery = errors.New("verification email delivery failed")
	ErrInvalidEmail  = errors.New("invalid email")
	ErrRateLimited   = errors.New("too many requests")
	ErrInvalidCode   = errors.New("invalid or expired code")
	ErrUnverified    = errors.New("email not verified by provider")
	ErrUnauthorized  = errors.New("unauthorized")
)

type User struct {
	ID          int64   `json:"id"`
	Email       string  `json:"email"`
	DisplayName *string `json:"display_name"`
	Bio         string  `json:"bio"`
	AvatarURL   *string `json:"avatar_url"`
}

type Service struct {
	db     *storedb.Pool
	mail   mailer.Mailer
	secret []byte
	cache  *cache.Store
}

func NewService(db *storedb.Pool, m mailer.Mailer, secret string) *Service {
	return &Service{db: db, mail: m, secret: []byte(secret)}
}

// ---------- email code ----------

type emailPurpose int

const (
	emailLogin emailPurpose = iota
	emailSignup
	passwordReset
)

var signupEmailPattern = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)

func (s *Service) StartEmail(ctx context.Context, email string, purpose emailPurpose) error {
	signup := purpose == emailSignup
	email = normalizeEmail(email)
	if len(email) < 3 || len(email) > 254 || !strings.Contains(email, "@") {
		return ErrInvalidEmail
	}

	if signup {
		if !signupEmailPattern.MatchString(email) {
			return ErrInvalidEmail
		}
		var taken bool
		if err := s.db.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM users WHERE email=$1)", email).Scan(&taken); err != nil {
			return err
		}
		if taken {
			return ErrEmailTaken
		}
	}

	if purpose == passwordReset {
		var exists bool
		if err := s.db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM users WHERE email=$1 AND password_hash IS NOT NULL)", email).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return nil
		}
	}
	var recent int
	err := s.db.QueryRow(ctx,
		`SELECT count(*) FROM login_tokens
		 WHERE email=$1 AND created_at > now(6) - INTERVAL 1 hour`, email).Scan(&recent)
	if err != nil {
		return err
	}
	if recent >= 5 {
		return ErrRateLimited
	}

	code, err := randomCode(purpose)
	if err != nil {
		return err
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	// Serialize reset requests with verification so a resend invalidates any prior grant.
	if purpose == passwordReset {
		if _, err := tx.Exec(ctx, "INSERT INTO transaction_locks VALUES (UNHEX(SHA2(CONCAT('auth:', $1),256))) ON DUPLICATE KEY UPDATE lock_key=lock_key", email); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE login_tokens SET reset_grant=NULL WHERE email=$1 AND reset_grant IS NOT NULL", email); err != nil {
			return err
		}
	}
	// only the newest code is valid
	if _, err := tx.Exec(ctx,
		`UPDATE login_tokens SET consumed_at=now(6)
		 WHERE email=$1 AND consumed_at IS NULL`, email); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO login_tokens (email, token_hash, expires_at, signup, password_reset)
		 VALUES ($1, $2, now(6) + INTERVAL 10 minute, $3, $4)`,
		email, s.codeHash(email, code), signup, purpose == passwordReset); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}

	subject := "Your verification code"
	body := mailer.Body{Text: "Your code is " + code + ". It expires in 10 minutes."}
	if purpose == passwordReset {
		subject = "Reset your Noise 7 password"
		body = mailer.PasswordReset(code)
	}
	if err := s.mail.Send(ctx, email, subject, body); err != nil {
		return fmt.Errorf("%w: %w", ErrEmailDelivery, err)
	}
	return nil
}

func (s *Service) VerifyEmail(ctx context.Context, email, code, ua string, purpose emailPurpose, password string) (string, User, error) {
	signup := purpose == emailSignup
	email = normalizeEmail(email)

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", User{}, err
	}
	defer tx.Rollback(ctx)

	if purpose == passwordReset {
		if _, err := tx.Exec(ctx, "INSERT INTO transaction_locks VALUES (UNHEX(SHA2(CONCAT('auth:', $1),256))) ON DUPLICATE KEY UPDATE lock_key=lock_key", email); err != nil {
			return "", User{}, err
		}
	}
	var id int64
	var stored string
	var attempts int
	err = tx.QueryRow(ctx,
		`SELECT id, token_hash, attempts FROM login_tokens
		 WHERE email=$1 AND signup=$2 AND password_reset=$3 AND consumed_at IS NULL AND expires_at > now(6)
		 ORDER BY created_at DESC LIMIT 1 FOR UPDATE`, email, signup, purpose == passwordReset).Scan(&id, &stored, &attempts)
	if errors.Is(err, storedb.ErrNoRows) {
		return "", User{}, ErrInvalidCode
	}
	if err != nil {
		return "", User{}, err
	}
	if attempts >= 5 {
		return "", User{}, ErrInvalidCode
	}

	if !hmac.Equal([]byte(stored), []byte(s.codeHash(email, strings.TrimSpace(code)))) {
		// persist the failed attempt, then report failure
		if _, err := tx.Exec(ctx,
			`UPDATE login_tokens SET attempts=attempts+1 WHERE id=$1`, id); err != nil {
			return "", User{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return "", User{}, err
		}
		return "", User{}, ErrInvalidCode
	}

	if _, err := tx.Exec(ctx,
		`UPDATE login_tokens SET consumed_at=now(6) WHERE id=$1`, id); err != nil {
		return "", User{}, err
	}

	// Signup grants only authorize account creation, never access to an existing account.
	if signup {
		grant := rand.Text()
		if _, err := tx.Exec(ctx, `UPDATE login_tokens SET signup_grant=$1, expires_at=now(6)+INTERVAL 15 minute WHERE id=$2`, tokenHash(grant), id); err != nil {
			return "", User{}, err
		}
		return grant, User{}, tx.Commit(ctx)
	}
	if purpose == passwordReset {
		if password != "" {
			// Older clients submit the code and new password together.
			return s.changePassword(ctx, tx, email, password, ua)
		}
		grant := rand.Text()
		if _, err := tx.Exec(ctx, `UPDATE login_tokens SET reset_grant=$1, expires_at=now(6)+INTERVAL 10 minute WHERE id=$2`, tokenHash(grant), id); err != nil {
			return "", User{}, err
		}
		return grant, User{}, tx.Commit(ctx)
	}
	token, user, err := s.loginTx(ctx, tx, "email", email, email, true, "", ua)
	if err != nil {
		return "", User{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", User{}, err
	}
	return token, user, nil
}

// ---------- shared by every login method ----------

// LoginWithProvider is used by Google (and later Apple).
func (s *Service) LoginWithProvider(ctx context.Context, provider, providerID, email string,
	emailVerified bool, name, ua string) (string, User, error) {

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", User{}, err
	}
	defer tx.Rollback(ctx)

	token, user, err := s.loginTx(ctx, tx, provider, providerID, normalizeEmail(email), emailVerified, name, ua)
	if err != nil {
		return "", User{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", User{}, err
	}
	return token, user, nil
}

// loginTx is the signInOrRegister function from the design.
func (s *Service) loginTx(ctx context.Context, tx storedb.Tx, provider, providerID, email string,
	emailVerified bool, name, ua string) (string, User, error) {

	var userID int64
	err := tx.QueryRow(ctx,
		`SELECT user_id FROM auth_identities WHERE provider=$1 AND provider_user_id=$2`,
		provider, providerID).Scan(&userID)

	switch {
	case err == nil:
		// known identity: just log in

	case errors.Is(err, storedb.ErrNoRows):
		if !emailVerified || email == "" {
			return "", User{}, ErrUnverified
		}
		// find-or-create the user by email, then link this identity
		err = tx.InsertID(ctx,
			`INSERT INTO users (email, display_name, email_verified_at)
			 VALUES ($1, NULLIF($2,''), now(6))
			 ON DUPLICATE KEY UPDATE id=LAST_INSERT_ID(id), email_verified_at = COALESCE(users.email_verified_at, now(6))
			`, email, name).Scan(&userID)
		if err != nil {
			return "", User{}, err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO auth_identities (user_id, provider, provider_user_id)
			 VALUES ($1,$2,$3) ON DUPLICATE KEY UPDATE id=id`,
			userID, provider, providerID); err != nil {
			return "", User{}, err
		}

	default:
		return "", User{}, err
	}

	var u User
	err = tx.WriteRow(ctx,
		`UPDATE users SET last_login_at=now(6) WHERE id=$1
		`, `SELECT id,email,display_name,bio,avatar_url FROM users WHERE id=$1`, userID).Scan(&u.ID, &u.Email, &u.DisplayName, &u.Bio, &u.AvatarURL)
	if err != nil {
		return "", User{}, err
	}

	token, err := newSession(ctx, tx, userID, ua)
	return token, u, err
}

// ---------- sessions ----------

func newSession(ctx context.Context, tx storedb.Tx, userID int64, ua string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	raw := base64.RawURLEncoding.EncodeToString(b)
	_, err := tx.Exec(ctx,
		`INSERT INTO sessions (user_id, token_hash, user_agent, expires_at)
		 VALUES ($1,$2,$3, now(6) + INTERVAL 60 day)`,
		userID, tokenHash(raw), ua)
	return raw, err
}

// ---------- helpers ----------

func normalizeEmail(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func randomCode(purpose emailPurpose) (string, error) {
	digits := 6
	if purpose == emailSignup || purpose == passwordReset {
		digits = 4
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(math.Pow10(digits))))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%0*d", digits, n.Int64()), nil
}

func (s *Service) codeHash(email, code string) string {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte(email + ":" + code))
	return hex.EncodeToString(m.Sum(nil))
}

func tokenHash(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}
