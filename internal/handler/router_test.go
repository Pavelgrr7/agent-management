package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"

	"claude-mgmt/internal/model"
	"claude-mgmt/internal/repository"
	"claude-mgmt/internal/service"
)

// ===== In-memory заглушки вместо PostgreSQL =====

type memUsers struct{ hash string }

func (m *memUsers) GetByUsername(_ context.Context, u string) (*model.User, error) {
	if u != "admin" {
		return nil, repository.ErrNotFound
	}
	return &model.User{ID: 1, Username: "admin", PasswordHash: m.hash}, nil
}
func (m *memUsers) Count(context.Context) (int, error)                            { return 1, nil }
func (m *memUsers) CreateIfNoUsers(context.Context, string, string) (bool, error) { return false, nil }

type memTemplates struct {
	mu     sync.Mutex
	nextID int64
	items  map[int64]model.Template
}

func (m *memTemplates) List(context.Context) ([]model.Template, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []model.Template
	for i := int64(1); i <= m.nextID; i++ {
		if t, ok := m.items[i]; ok {
			out = append(out, t)
		}
	}
	return out, nil
}
func (m *memTemplates) Create(_ context.Context, in model.TemplateInput) (model.Template, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	t := model.Template{ID: m.nextID, Title: in.Title, Body: in.Body, CreatedAt: time.Now()}
	m.items[t.ID] = t
	return t, nil
}
func (m *memTemplates) Update(_ context.Context, id int64, in model.TemplateInput) (model.Template, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.items[id]
	if !ok {
		return model.Template{}, repository.ErrNotFound
	}
	t.Title, t.Body = in.Title, in.Body
	m.items[id] = t
	return t, nil
}
func (m *memTemplates) Delete(_ context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.items[id]; !ok {
		return repository.ErrNotFound
	}
	delete(m.items, id)
	return nil
}

type memAudit struct {
	mu      sync.Mutex
	entries []model.AuditEntry
}

func (m *memAudit) Insert(_ context.Context, s, a, p string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries = append(m.entries, model.AuditEntry{ID: int64(len(m.entries) + 1), SessionName: s, ActionType: a, Payload: p})
	return nil
}
func (m *memAudit) List(_ context.Context, limit int) ([]model.AuditEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []model.AuditEntry
	for i := len(m.entries) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, m.entries[i])
	}
	return out, nil
}

type okPinger struct{}

func (okPinger) Ping(context.Context) error { return nil }

// fakeTmuxRunner: сессия "claude" существует, остальных нет.
func fakeTmuxRunner(_ context.Context, _ string, args ...string) ([]byte, []byte, error) {
	if args[0] == "list-sessions" {
		return []byte("claude\t1\t0\n"), nil, nil
	}
	for i, a := range args {
		if a == "-t" && args[i+1] != "=claude:" {
			return nil, []byte("can't find session: x"), &os.PathError{Op: "exit", Err: os.ErrInvalid}
		}
	}
	return []byte("\x1b[32mhello\x1b[0m\n"), nil, nil
}

// ===== Тестовое окружение =====

type testEnv struct {
	t     *testing.T
	srv   http.Handler
	token string
	audit *memAudit
}

const testPassword = "correct-horse-battery"

func newEnv(t *testing.T) *testEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	hash, _ := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.MinCost)
	auth, err := service.NewAuthService(&memUsers{hash: string(hash)}, []byte("0123456789abcdef0123456789abcdef"), time.Hour, log)
	if err != nil {
		t.Fatal(err)
	}

	base := t.TempDir()
	ws := filepath.Join(base, "ws")
	_ = os.MkdirAll(filepath.Join(ws, "proj"), 0o755)
	_ = os.WriteFile(filepath.Join(ws, "proj", "notes.txt"), []byte("file-content"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "page.html"), []byte("<script>alert(1)</script>"), 0o644)
	_ = os.WriteFile(filepath.Join(base, "passwd"), []byte("root:x:0:0"), 0o644)

	auditRepo := &memAudit{}
	audit := service.NewAuditService(auditRepo, log)
	files, err := service.NewFileService(ws, "git", service.ExecRunner, audit, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { files.Close() })
	sessions := service.NewSessionService("tmux", "", fakeTmuxRunner, audit, log)

	r, err := NewRouter(Deps{
		Auth:      auth,
		Tickets:   service.NewDownloadTickets(time.Minute),
		Sessions:  sessions,
		Files:     files,
		Templates: service.NewTemplateService(&memTemplates{items: map[int64]model.Template{}}),
		Audit:     audit,
		DB:        okPinger{},
		Log:       log,
	}, Options{})
	if err != nil {
		t.Fatal(err)
	}

	env := &testEnv{t: t, srv: r, audit: auditRepo}
	resp := env.do("POST", "/api/auth/login", "", `{"username":"admin","password":"`+testPassword+`"}`)
	env.expect(resp, http.StatusOK, "")
	var lr model.LoginResponse
	_ = json.Unmarshal(resp.Body.Bytes(), &lr)
	env.token = lr.Token
	return env
}

// do выполняет запрос. token == "" — без заголовка Authorization.
func (e *testEnv) do(method, path, token, body string) *httptest.ResponseRecorder {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	e.srv.ServeHTTP(w, req)
	return w
}

func (e *testEnv) auth(method, path, body string) *httptest.ResponseRecorder {
	return e.do(method, path, e.token, body)
}

// expect проверяет статус и (если errCode != "") код ошибки в едином формате.
func (e *testEnv) expect(w *httptest.ResponseRecorder, status int, errCode string) {
	e.t.Helper()
	if w.Code != status {
		e.t.Fatalf("status = %d, want %d; body: %s", w.Code, status, w.Body.String())
	}
	if errCode == "" {
		return
	}
	var er model.ErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &er); err != nil || er.Error != errCode || er.Message == "" {
		e.t.Fatalf("error body = %s, want error=%q with message", w.Body.String(), errCode)
	}
}

// ===== Тесты =====

func TestHealthIsPublic(t *testing.T) {
	e := newEnv(t)
	e.expect(e.do("GET", "/api/health", "", ""), http.StatusOK, "")
}

func TestAuth(t *testing.T) {
	e := newEnv(t)
	e.expect(e.do("POST", "/api/auth/login", "", `{"username":"admin","password":"wrong"}`), 401, "invalid_credentials")
	e.expect(e.do("POST", "/api/auth/login", "", `{"username":"admin"}`), 400, "validation_error")
	e.expect(e.do("POST", "/api/auth/login", "", `{bad json`), 400, "invalid_json")
	e.expect(e.do("POST", "/api/auth/login", "", ``), 400, "invalid_json")

	e.expect(e.do("GET", "/api/sessions", "", ""), 401, "unauthorized")
	e.expect(e.do("GET", "/api/sessions", "garbage.token.value", ""), 401, "invalid_token")
	e.expect(e.auth("GET", "/api/sessions", ""), 200, "")
}

func TestLoginRateLimit(t *testing.T) {
	e := newEnv(t) // newEnv уже сделал 1 успешный логин
	var last *httptest.ResponseRecorder
	for i := 0; i < loginBurst; i++ {
		last = e.do("POST", "/api/auth/login", "", `{"username":"admin","password":"wrong"}`)
	}
	e.expect(last, 429, "too_many_requests")
	if last.Header().Get("Retry-After") == "" {
		t.Error("429 must include Retry-After")
	}
}

func TestSessions(t *testing.T) {
	e := newEnv(t)

	w := e.auth("GET", "/api/sessions/claude/screen?lines=5", "")
	e.expect(w, 200, "")
	if !strings.Contains(w.Body.String(), `\u001b[32mhello`) {
		t.Errorf("ANSI colors must be preserved: %s", w.Body.String())
	}

	e.expect(e.auth("GET", "/api/sessions/claude/screen?lines=abc", ""), 400, "validation_error")
	e.expect(e.auth("GET", "/api/sessions/claude/screen?lines=0", ""), 400, "validation_error")
	e.expect(e.auth("GET", "/api/sessions/bad%20name/screen", ""), 400, "validation_error")
	e.expect(e.auth("GET", "/api/sessions/ghost/screen", ""), 404, "not_found")

	e.expect(e.auth("POST", "/api/sessions/claude/send", `{"text":"привет"}`), 200, "")
	e.expect(e.auth("POST", "/api/sessions/claude/send", `{"text":"   "}`), 400, "validation_error")
	e.expect(e.auth("POST", "/api/sessions/claude/send", `{"text":"a\u001b[2J"}`), 400, "validation_error")
	e.expect(e.auth("POST", "/api/sessions/claude/send", `{"text":123}`), 400, "invalid_json")
	e.expect(e.auth("POST", "/api/sessions/ghost/send", `{"text":"hi"}`), 404, "not_found")

	e.expect(e.auth("POST", "/api/sessions/claude/keys", `{"key":"Escape"}`), 200, "")
	e.expect(e.auth("POST", "/api/sessions/claude/keys", `{"key":"C-z"}`), 400, "validation_error")

	if n := len(e.audit.entries); n != 2 {
		t.Errorf("want 2 audit entries (prompt + key), got %d", n)
	}
}

func TestFilesAndPathTraversal(t *testing.T) {
	e := newEnv(t)

	e.expect(e.auth("GET", "/api/files", ""), 200, "")
	e.expect(e.auth("GET", "/api/files?dir=proj", ""), 200, "")
	e.expect(e.auth("GET", "/api/files?dir=nope", ""), 404, "not_found")
	e.expect(e.auth("GET", "/api/files?dir=..", ""), 403, "forbidden")

	e.expect(e.auth("GET", "/api/files/download?path=../../etc/passwd", ""), 403, "forbidden")
	e.expect(e.auth("GET", "/api/files/download?path=../passwd", ""), 403, "forbidden")
	e.expect(e.auth("GET", "/api/files/download?path=/etc/passwd", ""), 403, "forbidden")
	e.expect(e.auth("GET", "/api/files/download?path=proj%2F..%2F..%2Fpasswd", ""), 403, "forbidden")
	e.expect(e.auth("GET", "/api/files/download?path=missing.txt", ""), 404, "not_found")
	e.expect(e.auth("GET", "/api/files/download?path=proj", ""), 400, "validation_error")
	e.expect(e.do("GET", "/api/files/download?path=proj/notes.txt", "", ""), 401, "unauthorized")

	w := e.auth("GET", "/api/files/download?path=proj/notes.txt", "")
	e.expect(w, 200, "")
	if w.Body.String() != "file-content" {
		t.Errorf("body = %q", w.Body.String())
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, "notes.txt") {
		t.Errorf("Content-Disposition = %q", cd)
	}

	// HTML из рабочей папки не должен открываться в браузере как страница.
	w = e.auth("GET", "/api/files/download?path=page.html", "")
	if ct := w.Header().Get("Content-Type"); ct != "application/octet-stream" {
		t.Errorf("Content-Type for html = %q, want application/octet-stream", ct)
	}
}

func TestDownloadTicketFlow(t *testing.T) {
	e := newEnv(t)

	e.expect(e.do("POST", "/api/files/download-link", "", `{"path":"proj/notes.txt"}`), 401, "unauthorized")
	e.expect(e.auth("POST", "/api/files/download-link", `{"path":"../passwd"}`), 403, "forbidden")

	w := e.auth("POST", "/api/files/download-link", `{"path":"proj/notes.txt"}`)
	e.expect(w, 200, "")
	var link model.DownloadLink
	_ = json.Unmarshal(w.Body.Bytes(), &link)

	// Скачивание по тикету — без заголовка Authorization.
	w = e.do("GET", link.URL, "", "")
	e.expect(w, 200, "")
	if w.Body.String() != "file-content" {
		t.Errorf("body = %q", w.Body.String())
	}
	// Тикет одноразовый.
	e.expect(e.do("GET", link.URL, "", ""), 401, "invalid_ticket")

	// Тикет нельзя переиспользовать для другого файла.
	w = e.auth("POST", "/api/files/download-link", `{"path":"proj/notes.txt"}`)
	_ = json.Unmarshal(w.Body.Bytes(), &link)
	u, _ := url.Parse(link.URL)
	q := u.Query()
	q.Set("path", "page.html")
	e.expect(e.do("GET", "/api/files/download?"+q.Encode(), "", ""), 401, "invalid_ticket")

	if len(e.audit.entries) != 1 || e.audit.entries[0].ActionType != model.ActionDownloadFile {
		t.Errorf("audit = %+v", e.audit.entries)
	}
}

func TestTemplatesCRUD(t *testing.T) {
	e := newEnv(t)

	e.expect(e.auth("POST", "/api/templates", `{"title":"x","body":"b"}`), 400, "validation_error")
	e.expect(e.auth("POST", "/api/templates", `{"title":"ok title","body":""}`), 400, "validation_error")
	e.expect(e.auth("POST", "/api/templates", `{"title":"`+strings.Repeat("я", 101)+`","body":"b"}`), 400, "validation_error")

	w := e.auth("POST", "/api/templates", `{"title":"  Тесты  ","body":"go test ./..."}`)
	e.expect(w, 201, "")
	var tpl model.Template
	_ = json.Unmarshal(w.Body.Bytes(), &tpl)
	if tpl.ID != 1 || tpl.Title != "Тесты" || w.Header().Get("Location") != "/api/templates/1" {
		t.Fatalf("created = %+v, Location = %q", tpl, w.Header().Get("Location"))
	}

	e.expect(e.auth("PUT", "/api/templates/1", `{"title":"Новое","body":"новый текст"}`), 200, "")
	e.expect(e.auth("PUT", "/api/templates/999", `{"title":"Новое","body":"x"}`), 404, "not_found")
	e.expect(e.auth("PUT", "/api/templates/abc", `{"title":"Новое","body":"x"}`), 400, "validation_error")
	e.expect(e.auth("PUT", "/api/templates/-1", `{"title":"Новое","body":"x"}`), 400, "validation_error")

	w = e.auth("GET", "/api/templates", "")
	e.expect(w, 200, "")
	if !strings.Contains(w.Body.String(), "новый текст") {
		t.Errorf("list = %s", w.Body.String())
	}

	e.expect(e.auth("DELETE", "/api/templates/1", ""), 204, "")
	e.expect(e.auth("DELETE", "/api/templates/1", ""), 404, "not_found")

	w = e.auth("GET", "/api/templates", "")
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Errorf("empty list must be [], got %s", w.Body.String())
	}
}

func TestAudit(t *testing.T) {
	e := newEnv(t)
	e.auth("POST", "/api/sessions/claude/keys", `{"key":"Enter"}`)
	e.auth("POST", "/api/sessions/claude/keys", `{"key":"y"}`)

	w := e.auth("GET", "/api/audit?limit=1", "")
	e.expect(w, 200, "")
	var items []model.AuditEntry
	_ = json.Unmarshal(w.Body.Bytes(), &items)
	if len(items) != 1 || items[0].Payload != "y" {
		t.Errorf("want newest entry first, got %+v", items)
	}
	e.expect(e.auth("GET", "/api/audit?limit=0", ""), 400, "validation_error")
	e.expect(e.auth("GET", "/api/audit?limit=x", ""), 400, "validation_error")
}

func TestUnknownRouteAndMethod(t *testing.T) {
	e := newEnv(t)
	e.expect(e.auth("GET", "/api/nope", ""), 404, "not_found")
	e.expect(e.auth("PATCH", "/api/templates", ""), 405, "method_not_allowed")
}

func TestBodyTooLarge(t *testing.T) {
	e := newEnv(t)
	big := `{"title":"ok","body":"` + strings.Repeat("a", maxBodyBytes+10) + `"}`
	e.expect(e.auth("POST", "/api/templates", big), 413, "payload_too_large")
}

func TestWebUIHasCSP(t *testing.T) {
	e := newEnv(t)
	w := e.do("GET", "/", "", "")
	e.expect(w, 200, "")
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self' https://cdn.jsdelivr.net/npm/ansi_up@5.2.1/ansi_up.js") {
		t.Errorf("CSP = %q", csp)
	}
	if !bytes.Contains(w.Body.Bytes(), []byte(`integrity="sha384-`)) {
		t.Error("ansi_up script must have an SRI integrity attribute")
	}
}
