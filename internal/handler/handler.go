// Package handler — HTTP-слой на gin: маршруты, middleware, разбор запросов
// и единый формат ответов/ошибок. Бизнес-логики здесь нет: хендлер достаёт
// параметры из запроса, вызывает сервис и превращает результат в JSON.
package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"claude-mgmt/internal/apperr"
	"claude-mgmt/internal/model"
)

// Интерфейсы того, что хендлерам нужно от сервисов

type Authenticator interface {
	Login(ctx context.Context, username, password string) (model.LoginResponse, error)
	ParseAccessToken(raw string) (string, error)
}

type TicketStore interface {
	Issue(path string) (string, time.Time, error)
	Consume(id, path string) error
}

type Sessions interface {
	List(ctx context.Context) ([]model.Session, error)
	Capture(ctx context.Context, name string, lines int) (model.Screen, error)
	SendText(ctx context.Context, name, text string) error
	SendKey(ctx context.Context, name, key string) error
}

type Files interface {
	List(ctx context.Context, dir string) (model.DirListing, error)
	Changes(ctx context.Context, dir string) (model.GitChanges, error)
	CheckFile(path string) (string, error)
	OpenForDownload(ctx context.Context, path string) (*os.File, fs.FileInfo, error)
}

type Templates interface {
	List(ctx context.Context) ([]model.Template, error)
	Create(ctx context.Context, in model.TemplateInput) (model.Template, error)
	Update(ctx context.Context, id int64, in model.TemplateInput) (model.Template, error)
	Delete(ctx context.Context, id int64) error
}

type Audit interface {
	List(ctx context.Context, limit int) ([]model.AuditEntry, error)
}

type Pinger interface {
	Ping(ctx context.Context) error
}

// Deps — все зависимости HTTP-слоя. Собираются в main.go.
type Deps struct {
	Auth      Authenticator
	Tickets   TicketStore
	Sessions  Sessions
	Files     Files
	Templates Templates
	Audit     Audit
	DB        Pinger
	Log       *slog.Logger
}

// Handler — набор HTTP-обработчиков. Методы вида
// func (h *Handler) xxx(c *gin.Context) gin вызывает на каждый запрос.
type Handler struct {
	Deps
}

// Ключ, под которым requireAuth кладёт логин в контекст запроса gin.
const ctxUserKey = "username"

// maxBodyBytes — лимит тела JSON-запроса (промпт до 10 000 символов влезает с запасом).
const maxBodyBytes = 128 << 10

// fail — единая точка отправки ошибок клиенту.
// *apperr.Error -> его статус и сообщение; всё остальное -> 500 без деталей.
func (h *Handler) fail(c *gin.Context, err error) {
	var ae *apperr.Error
	if !errors.As(err, &ae) {
		h.Log.Error("internal error", "method", c.Request.Method, "path", c.Request.URL.Path, "err", err)
		c.AbortWithStatusJSON(http.StatusInternalServerError, model.ErrorResponse{
			Error:   "internal_error",
			Message: "Внутренняя ошибка сервера",
		})
		return
	}
	status := statusFor(ae.Kind)
	if status >= 500 {
		h.Log.Error("service unavailable", "path", c.Request.URL.Path, "code", ae.Code, "err", ae.Err)
	}
	c.AbortWithStatusJSON(status, model.ErrorResponse{Error: ae.Code, Message: ae.Message})
}

func statusFor(k apperr.Kind) int {
	switch k {
	case apperr.KindValidation:
		return http.StatusBadRequest
	case apperr.KindUnauthorized:
		return http.StatusUnauthorized
	case apperr.KindForbidden:
		return http.StatusForbidden
	case apperr.KindNotFound:
		return http.StatusNotFound
	case apperr.KindMethodNotAllowed:
		return http.StatusMethodNotAllowed
	case apperr.KindTooLarge:
		return http.StatusRequestEntityTooLarge
	case apperr.KindTooManyRequests:
		return http.StatusTooManyRequests
	case apperr.KindUnavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

// decodeJSON читает тело запроса в dst и переводит ошибки разбора в понятные 400.
func decodeJSON(c *gin.Context, dst any) error {
	dec := json.NewDecoder(c.Request.Body)
	if err := dec.Decode(dst); err != nil {
		var syntaxErr *json.SyntaxError
		var typeErr *json.UnmarshalTypeError
		var tooBig *http.MaxBytesError
		switch {
		case errors.Is(err, io.EOF):
			return apperr.InvalidJSON("Тело запроса пустое: ожидается JSON-объект")
		case errors.As(err, &tooBig):
			return apperr.New(apperr.KindTooLarge, "payload_too_large",
				fmt.Sprintf("Тело запроса больше %d КБ", maxBodyBytes>>10))
		case errors.As(err, &typeErr) && typeErr.Field != "":
			return apperr.InvalidJSON(fmt.Sprintf("Поле %q имеет неверный тип", typeErr.Field))
		case errors.As(err, &typeErr):
			return apperr.InvalidJSON("Ожидается JSON-объект")
		case errors.As(err, &syntaxErr), errors.Is(err, io.ErrUnexpectedEOF):
			return apperr.InvalidJSON("Тело запроса не является корректным JSON")
		default:
			return apperr.InvalidJSON("Тело запроса не является корректным JSON")
		}
	}
	if dec.More() {
		return apperr.InvalidJSON("Ожидается ровно один JSON-объект")
	}
	return nil
}

// bearerToken достаёт токен из заголовка "Authorization: Bearer <token>".
func bearerToken(header string) (string, bool) {
	scheme, token, ok := strings.Cut(strings.TrimSpace(header), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	return token, token != ""
}
