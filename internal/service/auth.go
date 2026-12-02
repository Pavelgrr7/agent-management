// Package service — бизнес-логика: авторизация, работа с tmux, файлами,
// шаблонами и аудитом. Сервисы ничего не знают про HTTP и gin: на вход
// получают обычные Go-значения, на выход отдают модели или *apperr.Error.
package service

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"

	"claude-mgmt/internal/apperr"
	"claude-mgmt/internal/model"
	"claude-mgmt/internal/repository"
)

// UserRepository — то, что AuthService требует от хранилища пользователей.
// В Go интерфейс принято объявлять там, где он используется (здесь),
// а не там, где реализован (repository). Реализации не нужно явно
// «implements»: достаточно иметь методы с такими сигнатурами.
// Это же позволяет подсунуть в тестах простой фейк вместо БД.
type UserRepository interface {
	GetByUsername(ctx context.Context, username string) (*model.User, error)
	Count(ctx context.Context) (int, error)
	CreateIfNoUsers(ctx context.Context, username, passwordHash string) (bool, error)
}

const (
	jwtIssuer   = "agent-bridge"
	jwtAudience = "api"
	bcryptCost  = 12 // ~250 мс на хеш: дорого для перебора, терпимо для логина
)

var errInvalidCredentials = apperr.Unauthorized("invalid_credentials", "Неверный логин или пароль")

type AuthService struct {
	users     UserRepository
	secret    []byte
	tokenTTL  time.Duration
	dummyHash []byte           // для выравнивания времени ответа, см. Login
	now       func() time.Time // подменяется в тестах
	log       *slog.Logger
}

func NewAuthService(users UserRepository, secret []byte, tokenTTL time.Duration, log *slog.Logger) (*AuthService, error) {
	// Хеш случайного пароля, который никто не знает. Сравниваем с ним,
	// когда пользователя не существует, — подробности в Login.
	dummy, err := bcrypt.GenerateFromPassword([]byte(rand.Text()), bcryptCost)
	if err != nil {
		return nil, fmt.Errorf("generate dummy hash: %w", err)
	}
	return &AuthService{
		users:     users,
		secret:    secret,
		tokenTTL:  tokenTTL,
		dummyHash: dummy,
		now:       time.Now,
		log:       log,
	}, nil
}

// EnsureAdmin создаёт первого пользователя, если таблица users пустая.
// Если пользователи уже есть, ADMIN_PASSWORD игнорируется: сменить пароль
// через переменную окружения нельзя, это сделано намеренно.
func (s *AuthService) EnsureAdmin(ctx context.Context, username, password string) error {
	n, err := s.users.Count(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		s.log.Info("users table is not empty, admin seeding skipped")
		return nil
	}
	if password == "" {
		return errors.New("users table is empty: set ADMIN_PASSWORD to create the first user")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return fmt.Errorf("hash admin password: %w", err)
	}
	created, err := s.users.CreateIfNoUsers(ctx, username, string(hash))
	if err != nil {
		return err
	}
	if created {
		s.log.Info("admin user created", "username", username)
	}
	return nil
}

// Login проверяет логин и пароль и выдаёт JWT.
func (s *AuthService) Login(ctx context.Context, username, password string) (model.LoginResponse, error) {
	user, err := s.users.GetByUsername(ctx, username)
	if err != nil && !errors.Is(err, repository.ErrNotFound) {
		return model.LoginResponse{}, err // ошибка БД, будет 500
	}

	// bcrypt выполняем ВСЕГДА, даже для несуществующего пользователя.
	// Иначе по времени ответа можно было бы понять, существует ли логин:
	// ответ «нет такого пользователя» пришёл бы мгновенно, а
	// «неверный пароль» только через ~250 мс.
	hash := s.dummyHash
	if user != nil {
		hash = []byte(user.PasswordHash)
	}
	cmpErr := bcrypt.CompareHashAndPassword(hash, []byte(password))
	if user == nil || cmpErr != nil {
		return model.LoginResponse{}, errInvalidCredentials
	}

	now := s.now()
	exp := now.Add(s.tokenTTL)
	claims := jwt.RegisteredClaims{
		Issuer:    jwtIssuer,
		Subject:   user.Username,
		Audience:  jwt.ClaimStrings{jwtAudience},
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(exp),
		ID:        rand.Text(),
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(s.secret)
	if err != nil {
		return model.LoginResponse{}, fmt.Errorf("sign token: %w", err)
	}
	return model.LoginResponse{Token: token, TokenType: "Bearer", ExpiresAt: exp.UTC()}, nil
}

// ParseAccessToken проверяет подпись и срок действия JWT и возвращает логин.
func (s *AuthService) ParseAccessToken(raw string) (string, error) {
	claims := &jwt.RegisteredClaims{}
	_, err := jwt.ParseWithClaims(raw, claims,
		func(*jwt.Token) (any, error) { return s.secret, nil },
		// Явно разрешаем только HS256: защита от подмены алгоритма
		// (классическая атака с alg=none или alg=RS256).
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(jwtIssuer),
		jwt.WithAudience(jwtAudience),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(s.now),
	)
	switch {
	case errors.Is(err, jwt.ErrTokenExpired):
		return "", apperr.Unauthorized("token_expired", "Срок действия токена истёк, войдите заново")
	case err != nil:
		return "", apperr.Unauthorized("invalid_token", "Недействительный токен")
	}
	return claims.Subject, nil
}
