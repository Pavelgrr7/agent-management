package model

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"claude-mgmt/internal/apperr"
)

// Лимиты полей. Длина считается в символах (рунах), а не в байтах,
// чтобы «Привет» было 6 символов, а не 12 байт.
const (
	TemplateTitleMin = 2
	TemplateTitleMax = 100
	TemplateBodyMax  = 10000
	PromptTextMax    = 10000
	UsernameMax      = 64
	PasswordMaxBytes = 72 // bcrypt учитывает только первые 72 байта
)

// Normalize убирает пробелы по краям. Вызывается перед Validate.
func (in *TemplateInput) Normalize() {
	in.Title = strings.TrimSpace(in.Title)
	in.Body = strings.TrimSpace(in.Body)
}

func (in TemplateInput) Validate() error {
	if n := utf8.RuneCountInString(in.Title); n < TemplateTitleMin || n > TemplateTitleMax {
		return apperr.Validation(fmt.Sprintf(
			"Поле title обязательно и должно содержать от %d до %d символов", TemplateTitleMin, TemplateTitleMax))
	}
	if in.Body == "" {
		return apperr.Validation("Поле body обязательно")
	}
	if utf8.RuneCountInString(in.Body) > TemplateBodyMax {
		return apperr.Validation(fmt.Sprintf("Поле body не должно превышать %d символов", TemplateBodyMax))
	}
	return nil
}

func (r LoginRequest) Validate() error {
	if strings.TrimSpace(r.Username) == "" || utf8.RuneCountInString(r.Username) > UsernameMax {
		return apperr.Validation(fmt.Sprintf("Поле username обязательно (до %d символов)", UsernameMax))
	}
	if r.Password == "" || len(r.Password) > PasswordMaxBytes {
		return apperr.Validation(fmt.Sprintf("Поле password обязательно (до %d байт)", PasswordMaxBytes))
	}
	return nil
}

// Normalize приводит переводы строк к \n (Windows-браузеры могут прислать \r\n).
func (r *SendPromptRequest) Normalize() {
	r.Text = strings.ReplaceAll(r.Text, "\r\n", "\n")
}

func (r SendPromptRequest) Validate() error {
	if strings.TrimSpace(r.Text) == "" {
		return apperr.Validation("Поле text обязательно и не может быть пустым")
	}
	if utf8.RuneCountInString(r.Text) > PromptTextMax {
		return apperr.Validation(fmt.Sprintf("Поле text не должно превышать %d символов", PromptTextMax))
	}
	if !utf8.ValidString(r.Text) {
		return apperr.Validation("Поле text должно быть в кодировке UTF-8")
	}
	// Управляющие символы (ESC, \r, ^C и т.п.) внутри текста могли бы «нажимать
	// клавиши» в терминале. Для спецклавиш есть отдельный эндпоинт /keys.
	for _, ch := range r.Text {
		if unicode.IsControl(ch) && ch != '\n' && ch != '\t' {
			return apperr.Validation(fmt.Sprintf(
				"Поле text содержит управляющий символ U+%04X; для спецклавиш используйте /keys", ch))
		}
	}
	return nil
}
