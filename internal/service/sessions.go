package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"claude-mgmt/internal/apperr"
	"claude-mgmt/internal/model"
)

// Имя сессии из URL проверяется регуляркой ДО любого вызова tmux.
var sessionNameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// AllowedKeys — белый список спецклавиш: имя в API -> имя клавиши в tmux.
// Всё, чего здесь нет, отклоняется с кодом 400.
var AllowedKeys = map[string]string{
	"Enter":  "Enter",
	"Escape": "Escape",
	"C-c":    "C-c",
	"Up":     "Up",
	"Down":   "Down",
	"Left":   "Left",
	"Right":  "Right",
	"Tab":    "Tab",
	"y":      "y",
	"n":      "n",
	"1":      "1",
	"2":      "2",
	"3":      "3",
}

// AllowedKeyNames — тот же список в фиксированном порядке (для сообщений об ошибках).
var AllowedKeyNames = []string{"Enter", "Escape", "C-c", "Up", "Down", "Left", "Right", "Tab", "y", "n", "1", "2", "3"}

const (
	ScreenLinesDefault = 150
	ScreenLinesMax     = 2000

	tmuxTimeout = 5 * time.Second

	// Пауза между текстом и Enter. TUI-приложения (Claude Code) могут принять
	// текст и Enter, пришедшие одним куском, за вставку из буфера, и тогда
	// Enter станет переводом строки, а не отправкой.
	enterDelay = 150 * time.Millisecond

	// tmux передаёт команду от клиента серверу одним сообщением (до 16 КБ),
	// поэтому длинный текст отправляем кусками.
	sendChunkBytes = 4096
)

// Внутренние ошибки-маркеры, которые tmux() возвращает по stderr.
var (
	errTmuxNoServer        = errors.New("tmux server is not running")
	errTmuxSessionNotFound = errors.New("tmux session not found")
)

type SessionService struct {
	tmuxBin    string
	socket     string
	run        CommandRunner
	audit      AuditRecorder
	log        *slog.Logger
	enterDelay time.Duration
}

func NewSessionService(tmuxBin, socket string, run CommandRunner, audit AuditRecorder, log *slog.Logger) *SessionService {
	return &SessionService{
		tmuxBin:    tmuxBin,
		socket:     socket,
		run:        run,
		audit:      audit,
		log:        log,
		enterDelay: enterDelay,
	}
}

// List возвращает список сессий. Если tmux-сервер не запущен, это не ошибка,
// а просто пустой список.
func (s *SessionService) List(ctx context.Context) ([]model.Session, error) {
	out, err := s.tmux(ctx, "list-sessions", "-F", "#{session_name}\t#{session_windows}\t#{session_attached}")
	if errors.Is(err, errTmuxNoServer) {
		return []model.Session{}, nil
	}
	if err != nil {
		return nil, err
	}

	sessions := []model.Session{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) != 3 {
			continue
		}
		windows, _ := strconv.Atoi(parts[1])
		attached, _ := strconv.Atoi(parts[2]) // число подключённых клиентов
		sessions = append(sessions, model.Session{Name: parts[0], Windows: windows, Attached: attached > 0})
	}
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].Name < sessions[j].Name })
	return sessions, nil
}

// Capture возвращает последние `lines` строк активной панели с ANSI-цветами.
func (s *SessionService) Capture(ctx context.Context, name string, lines int) (model.Screen, error) {
	if err := validateSessionName(name); err != nil {
		return model.Screen{}, err
	}
	if lines < 1 || lines > ScreenLinesMax {
		return model.Screen{}, apperr.Validation(fmt.Sprintf("Параметр lines должен быть от 1 до %d", ScreenLinesMax))
	}

	// -p: вывести в stdout; -e: сохранить ANSI escape-последовательности (цвета);
	// -S -N: начать с N-й строки истории (scrollback) выше видимой области.
	out, err := s.tmux(ctx, "capture-pane", "-p", "-e", "-t", target(name), "-S", "-"+strconv.Itoa(lines))
	if err != nil {
		return model.Screen{}, s.sessionErr(name, err)
	}

	content, n := lastLines(string(out), lines)
	return model.Screen{Session: name, Lines: n, Content: content}, nil
}

// SendText вводит текст в сессию и нажимает Enter.
func (s *SessionService) SendText(ctx context.Context, name, text string) error {
	if err := validateSessionName(name); err != nil {
		return err
	}
	for _, chunk := range splitUTF8(text, sendChunkBytes) {
		// -l: текст посылается буквально, а не как имена клавиш («Enter» в
		// тексте так и останется словом). "--" означает конец флагов:
		// текст, начинающийся с «-», не примут за опцию.
		if _, err := s.tmux(ctx, "send-keys", "-t", target(name), "-l", "--", escapeTmuxArg(chunk)); err != nil {
			return s.sessionErr(name, err)
		}
	}

	select {
	case <-time.After(s.enterDelay):
	case <-ctx.Done():
		return ctx.Err()
	}

	if _, err := s.tmux(ctx, "send-keys", "-t", target(name), "Enter"); err != nil {
		return s.sessionErr(name, err)
	}

	s.log.Info("prompt sent", "session", name, "chars", utf8.RuneCountInString(text))
	s.audit.Record(ctx, name, model.ActionSendPrompt, text)
	return nil
}

// SendKey нажимает одну спецклавишу из белого списка.
func (s *SessionService) SendKey(ctx context.Context, name, key string) error {
	if err := validateSessionName(name); err != nil {
		return err
	}
	tmuxKey, ok := AllowedKeys[key]
	if !ok {
		return apperr.Validation("Клавиша не из белого списка. Разрешены: " + strings.Join(AllowedKeyNames, ", "))
	}
	if _, err := s.tmux(ctx, "send-keys", "-t", target(name), tmuxKey); err != nil {
		return s.sessionErr(name, err)
	}

	s.log.Info("key sent", "session", name, "key", key)
	s.audit.Record(ctx, name, model.ActionSendKey, key)
	return nil
}

// tmux запускает `tmux <args>` и переводит типичные ошибки в понятные.
func (s *SessionService) tmux(ctx context.Context, args ...string) ([]byte, error) {
	if s.socket != "" {
		args = append([]string{"-S", s.socket}, args...)
	}
	ctx, cancel := context.WithTimeout(ctx, tmuxTimeout)
	defer cancel()

	stdout, stderr, err := s.run(ctx, s.tmuxBin, args...)
	if err == nil {
		return stdout, nil
	}

	msg := strings.TrimSpace(string(stderr))
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return nil, apperr.Unavailable("tmux_unavailable", "tmux не установлен на сервере", err)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return nil, apperr.Unavailable("tmux_timeout", "tmux не ответил вовремя", err)
	case strings.Contains(msg, "Permission denied"):
		return nil, apperr.Unavailable("tmux_unavailable", "Нет доступа к сокету tmux (проверьте UID и монтирование сокета)", err)
	case strings.Contains(msg, "no server running"),
		strings.Contains(msg, "error connecting to") && strings.Contains(msg, "No such file"):
		return nil, errTmuxNoServer
	case strings.Contains(msg, "can't find"):
		return nil, errTmuxSessionNotFound
	default:
		return nil, fmt.Errorf("tmux %s failed: %w: %s", args[0], err, msg)
	}
}

// sessionErr: «нет сервера» и «нет сессии» для клиента означают одно — 404.
func (s *SessionService) sessionErr(name string, err error) error {
	if errors.Is(err, errTmuxNoServer) || errors.Is(err, errTmuxSessionNotFound) {
		return apperr.NotFound(fmt.Sprintf("tmux-сессия %q не найдена", name))
	}
	return err
}

func validateSessionName(name string) error {
	if !sessionNameRe.MatchString(name) {
		return apperr.Validation("Недопустимое имя сессии: разрешены латинские буквы, цифры, _ и - (от 1 до 64 символов)")
	}
	return nil
}

// target формирует адрес панели для tmux.
// "=" требует точного совпадения имени: без него tmux ищет по префиксу,
// и запрос к сессии "app" мог бы попасть в сессию "app-old".
// ":" в конце означает текущее окно и активную панель этой сессии.
func target(name string) string {
	return "=" + name + ":"
}

// escapeTmuxArg защищает аргумент, который заканчивается на «;».
// tmux считает «;» в конце аргумента разделителем команд и отрезает его,
// поэтому промпт «исправь баг;» дошёл бы без точки с запятой.
// Экранирование: «\;» в конце tmux превращает обратно в «;».
func escapeTmuxArg(s string) string {
	if strings.HasSuffix(s, ";") {
		return s[:len(s)-1] + `\;`
	}
	return s
}

// splitUTF8 режет строку на куски не длиннее max байт, не разрывая
// многобайтовые символы (кириллица в UTF-8 занимает 2 байта).
func splitUTF8(s string, max int) []string {
	var chunks []string
	for len(s) > max {
		cut := max
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		chunks = append(chunks, s[:cut])
		s = s[cut:]
	}
	return append(chunks, s)
}

// ansiSGR — escape-последовательность цвета/стиля, например \x1b[1;31m.
var ansiSGR = regexp.MustCompile(`\x1b\[[0-9;:]*m`)

// lastLines убирает пустые строки в конце (незаполненная часть экрана)
// и оставляет последние n строк.
func lastLines(out string, n int) (string, int) {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	for len(lines) > 0 && strings.TrimSpace(ansiSGR.ReplaceAllString(lines[len(lines)-1], "")) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n"), len(lines)
}
