// Package apperr описывает «ожидаемые» ошибки приложения: такие, которые
// нужно показать клиенту с конкретным HTTP-кодом и понятным сообщением.
//
// Сервисы возвращают *apperr.Error, а HTTP-слой (internal/handler) по полю Kind
// выбирает статус-код. Любая другая ошибка (не *apperr.Error) считается
// внутренней: клиент получит 500 без подробностей, а детали уйдут только в лог.
package apperr

import "fmt"

// Kind — категория ошибки
type Kind int

const (
	KindInternal         Kind = iota // 500
	KindValidation                   // 400
	KindUnauthorized                 // 401
	KindForbidden                    // 403
	KindNotFound                     // 404
	KindMethodNotAllowed             // 405
	KindTooLarge                     // 413
	KindTooManyRequests              // 429
	KindUnavailable                  // 503
)

// Error — ошибка с категорией, машинным кодом и человекочитаемым сообщением.
type Error struct {
	Kind    Kind
	Code    string
	Message string
	Err     error // исходная ошибка только для логов
}

func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.Err)
	}
	return e.Code + ": " + e.Message
}

func (e *Error) Unwrap() error { return e.Err }

func Validation(msg string) *Error {
	return &Error{Kind: KindValidation, Code: "validation_error", Message: msg}
}

func InvalidJSON(msg string) *Error {
	return &Error{Kind: KindValidation, Code: "invalid_json", Message: msg}
}

func Unauthorized(code, msg string) *Error {
	return &Error{Kind: KindUnauthorized, Code: code, Message: msg}
}

func Forbidden(msg string) *Error {
	return &Error{Kind: KindForbidden, Code: "forbidden", Message: msg}
}

func NotFound(msg string) *Error {
	return &Error{Kind: KindNotFound, Code: "not_found", Message: msg}
}

func Unavailable(code, msg string, err error) *Error {
	return &Error{Kind: KindUnavailable, Code: code, Message: msg, Err: err}
}

// New — для редких случаев, когда нужен нестандартный код.
func New(kind Kind, code, msg string) *Error {
	return &Error{Kind: kind, Code: code, Message: msg}
}
