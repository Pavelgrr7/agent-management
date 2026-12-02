// Package model — структуры данных, которые ходят между слоями:
// записи из БД, тела запросов и ответов API.
//
// Теги `json:"..."` задают имена полей в JSON (snake_case),
// `example:"..."` используются только для Swagger-документации.
package model

import "time"

// Авторизация

type User struct {
	ID           int64
	Username     string
	PasswordHash string
	CreatedAt    time.Time
}

type LoginRequest struct {
	Username string `json:"username" example:"admin"`
	Password string `json:"password" example:"your-password"`
}

type LoginResponse struct {
	Token     string    `json:"token"`
	TokenType string    `json:"token_type" example:"Bearer"`
	ExpiresAt time.Time `json:"expires_at"`
}

// ===== tmux =====

type Session struct {
	Name     string `json:"name" example:"claude"`
	Windows  int    `json:"windows" example:"1"`
	Attached bool   `json:"attached" example:"false"`
}

type Screen struct {
	Session string `json:"session" example:"claude"`
	Lines   int    `json:"lines" example:"150"`  // сколько строк реально вернули
	Content string `json:"content" example:"$ "` // текст с ANSI escape-последовательностями
}

type SendPromptRequest struct {
	Text string `json:"text" example:"Покажи git diff"`
}

type SendKeyRequest struct {
	Key string `json:"key" example:"Enter"`
}

// ===== Файлы =====

type FileEntry struct {
	Name    string    `json:"name" example:"main.go"`
	Path    string    `json:"path" example:"project/cmd/main.go"` // относительно рабочей папки
	IsDir   bool      `json:"is_dir"`
	Size    int64     `json:"size" example:"1024"`
	ModTime time.Time `json:"mod_time"`
}

type DirListing struct {
	Dir     string      `json:"dir" example:"project"`
	Entries []FileEntry `json:"entries"`
}

type GitChange struct {
	Status   string `json:"status" example:" M"`                // два символа XY, как в git status --short: " M", "M ", "??", "R "...
	Path     string `json:"path" example:"project/cmd/main.go"` // относительно рабочей папки
	OrigPath string `json:"orig_path,omitempty"`                // старое имя для переименований
}

type GitChanges struct {
	Dir     string      `json:"dir" example:"project"`
	Changes []GitChange `json:"changes"`
}

type DownloadLinkRequest struct {
	Path string `json:"path" example:"project/README.md"`
}

type DownloadLink struct {
	URL       string    `json:"url" example:"/api/files/download?path=project%2FREADME.md&ticket=..."`
	ExpiresAt time.Time `json:"expires_at"`
}

// ===== Шаблоны промптов =====

type Template struct {
	ID        int64     `json:"id" example:"1"`
	Title     string    `json:"title" example:"Запусти тесты"`
	Body      string    `json:"body" example:"Запусти go test ./... и исправь падающие тесты"`
	CreatedAt time.Time `json:"created_at"`
}

type TemplateInput struct {
	Title string `json:"title" example:"Запусти тесты"`
	Body  string `json:"body" example:"Запусти go test ./... и исправь падающие тесты"`
}

// Аудит

// Типы действий в command_audit_log.
const (
	ActionSendPrompt   = "SEND_PROMPT"
	ActionSendKey      = "SEND_KEY"
	ActionDownloadFile = "DOWNLOAD_FILE"
)

// AuditNoSession пишется в session_name для действий, не привязанных к tmux
// (скачивание файла). Колонка по схеме NOT NULL, поэтому NULL не подходит.
const AuditNoSession = "-"

type AuditEntry struct {
	ID          int64     `json:"id" example:"42"`
	SessionName string    `json:"session_name" example:"claude"`
	ActionType  string    `json:"action_type" example:"SEND_PROMPT"`
	Payload     string    `json:"payload" example:"Покажи git diff"`
	CreatedAt   time.Time `json:"created_at"`
}

// Общие ответы

// ErrorResponse — единый формат ошибки для всех эндпоинтов.
type ErrorResponse struct {
	Error   string `json:"error" example:"validation_error"`
	Message string `json:"message" example:"Поле title обязательно и должно содержать от 2 до 100 символов"`
}

type StatusResponse struct {
	Status string `json:"status" example:"ok"`
}

type HealthResponse struct {
	Status   string `json:"status" example:"ok"`
	Service  string `json:"service" example:"agent-bridge"`
	Database string `json:"database" example:"ok"`
}
