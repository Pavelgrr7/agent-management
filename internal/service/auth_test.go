package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"

	"claude-mgmt/internal/apperr"
	"claude-mgmt/internal/model"
	"claude-mgmt/internal/repository"
)

type fakeUsers struct {
	users map[string]*model.User
}

func (f *fakeUsers) GetByUsername(_ context.Context, username string) (*model.User, error) {
	if u, ok := f.users[username]; ok {
		return u, nil
	}
	return nil, repository.ErrNotFound
}

func (f *fakeUsers) Count(context.Context) (int, error) { return len(f.users), nil }

func (f *fakeUsers) CreateIfNoUsers(_ context.Context, username, hash string) (bool, error) {
	if len(f.users) > 0 {
		return false, nil
	}
	f.users[username] = &model.User{ID: 1, Username: username, PasswordHash: hash}
	return true, nil
}

var testSecret = []byte("test-secret-test-secret-test-secret-!!")

func newTestAuth(t *testing.T) (*AuthService, *fakeUsers) {
	t.Helper()
	users := &fakeUsers{users: map[string]*model.User{}}
	a, err := NewAuthService(users, testSecret, time.Hour, discardLog)
	must(t, err)
	must(t, a.EnsureAdmin(context.Background(), "admin", "correct-horse-battery"))
	return a, users
}

func TestLoginAndParse(t *testing.T) {
	a, _ := newTestAuth(t)

	resp, err := a.Login(context.Background(), "admin", "correct-horse-battery")
	must(t, err)
	if resp.TokenType != "Bearer" || resp.Token == "" {
		t.Fatalf("bad response: %+v", resp)
	}
	user, err := a.ParseAccessToken(resp.Token)
	if err != nil || user != "admin" {
		t.Fatalf("ParseAccessToken = %q, %v", user, err)
	}
}

func TestLoginFailures(t *testing.T) {
	a, _ := newTestAuth(t)
	for _, tc := range [][2]string{{"admin", "wrong-password"}, {"ghost", "correct-horse-battery"}} {
		_, err := a.Login(context.Background(), tc[0], tc[1])
		if kindOf(err) != apperr.KindUnauthorized {
			t.Errorf("Login(%q): want 401, got %v", tc[0], err)
		}
	}
}

func TestEnsureAdmin(t *testing.T) {
	a, users := newTestAuth(t)
	if err := bcrypt.CompareHashAndPassword([]byte(users.users["admin"].PasswordHash), []byte("correct-horse-battery")); err != nil {
		t.Fatal("stored hash must be bcrypt of ADMIN_PASSWORD")
	}
	// Повторный старт: пользователь уже есть, новый пароль игнорируется.
	must(t, a.EnsureAdmin(context.Background(), "admin", "another-password-123"))
	if _, err := a.Login(context.Background(), "admin", "another-password-123"); err == nil {
		t.Fatal("ADMIN_PASSWORD must not override an existing user")
	}

	empty, err := NewAuthService(&fakeUsers{users: map[string]*model.User{}}, testSecret, time.Hour, discardLog)
	must(t, err)
	if err := empty.EnsureAdmin(context.Background(), "admin", ""); err == nil {
		t.Fatal("empty users table without ADMIN_PASSWORD must fail")
	}
}

func TestParseAccessToken_Rejects(t *testing.T) {
	a, _ := newTestAuth(t)
	now := time.Now()

	sign := func(method jwt.SigningMethod, key any, claims jwt.RegisteredClaims) string {
		s, err := jwt.NewWithClaims(method, claims).SignedString(key)
		must(t, err)
		return s
	}
	valid := jwt.RegisteredClaims{
		Issuer: jwtIssuer, Subject: "admin", Audience: jwt.ClaimStrings{jwtAudience},
		ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
	}

	expired := valid
	expired.ExpiresAt = jwt.NewNumericDate(now.Add(-time.Minute))
	otherAud := valid
	otherAud.Audience = jwt.ClaimStrings{"download"}
	noExp := valid
	noExp.ExpiresAt = nil

	cases := map[string]string{
		"garbage":      "not-a-jwt",
		"wrong secret": sign(jwt.SigningMethodHS256, []byte("another-secret-another-secret-123"), valid),
		"alg none":     sign(jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, valid),
		"HS512":        sign(jwt.SigningMethodHS512, testSecret, valid),
		"expired":      sign(jwt.SigningMethodHS256, testSecret, expired),
		"other aud":    sign(jwt.SigningMethodHS256, testSecret, otherAud),
		"no exp":       sign(jwt.SigningMethodHS256, testSecret, noExp),
	}
	for name, tok := range cases {
		_, err := a.ParseAccessToken(tok)
		if kindOf(err) != apperr.KindUnauthorized {
			t.Errorf("%s: want 401, got %v", name, err)
		}
	}
	if _, err := a.ParseAccessToken(cases["expired"]); !strings.Contains(err.Error(), "token_expired") {
		t.Errorf("expired token must report token_expired, got %v", err)
	}
}

func TestDownloadTickets(t *testing.T) {
	tk := NewDownloadTickets(time.Minute)

	id, _, err := tk.Issue("a/b.txt")
	must(t, err)
	if err := tk.Consume(id, "a/b.txt"); err != nil {
		t.Fatalf("first use must succeed: %v", err)
	}
	if err := tk.Consume(id, "a/b.txt"); kindOf(err) != apperr.KindUnauthorized {
		t.Fatalf("second use must fail, got %v", err)
	}

	id2, _, _ := tk.Issue("a/b.txt")
	if err := tk.Consume(id2, "other.txt"); err == nil {
		t.Fatal("ticket for another path must fail")
	}
	if err := tk.Consume(id2, "a/b.txt"); err == nil {
		t.Fatal("ticket must be burned after a mismatched attempt")
	}

	now := time.Now()
	tk.now = func() time.Time { return now }
	id3, _, _ := tk.Issue("x")
	tk.now = func() time.Time { return now.Add(2 * time.Minute) }
	if err := tk.Consume(id3, "x"); err == nil {
		t.Fatal("expired ticket must fail")
	}
}
