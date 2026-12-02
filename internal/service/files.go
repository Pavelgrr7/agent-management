package service

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"claude-mgmt/internal/apperr"
	"claude-mgmt/internal/model"
)

const gitTimeout = 10 * time.Second

// FileService даёт доступ к файлам ТОЛЬКО внутри рабочей папки (WORKSPACE_DIR).
//
// Защита от выхода за её пределы двухуровневая:
//  1. resolve(): filepath.Clean и проверка префикса. Ловит ../../etc/passwd
//     и абсолютные пути и отвечает 403 (так требует task).
//  2. os.Root: все открытия файлов идут через него. Это механизм Go 1.24+,
//     который на уровне ОС не даёт выйти за корень, в том числе через
//     симлинки. Без него файл workspace/evil -> /proc/self/environ прошёл бы
//     проверку префикса и выдал бы переменные окружения сервиса с JWT_SECRET
//     и паролем БД.
type FileService struct {
	rootDir string   // абсолютный путь к рабочей папке, симлинки раскрыты
	root    *os.Root // «песочница» для открытия файлов
	gitBin  string
	run     CommandRunner
	audit   AuditRecorder
	log     *slog.Logger
}

func NewFileService(dir, gitBin string, run CommandRunner, audit AuditRecorder, log *slog.Logger) (*FileService, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("workspace dir: %w", err)
	}
	evalSymlinks, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("workspace dir %q: %w", dir, err)
	}
	root, err := os.OpenRoot(evalSymlinks)
	if err != nil {
		return nil, fmt.Errorf("open workspace root: %w", err)
	}
	return &FileService{rootDir: evalSymlinks, root: root, gitBin: gitBin, run: run, audit: audit, log: log}, nil
}

func (s *FileService) Close() error { return s.root.Close() }

// resolve превращает путь из запроса в чистый относительный путь внутри
// рабочей папки или возвращает 403.
// Пустая строка означает корень рабочей папки (".").
func (s *FileService) resolve(p string) (string, error) {
	p = strings.TrimSpace(p)
	if strings.ContainsRune(p, 0) {
		return "", apperr.Validation("Путь содержит недопустимый символ")
	}
	if p == "" {
		return ".", nil
	}

	native := filepath.FromSlash(p) // в API пути всегда через «/»
	if filepath.IsAbs(native) || filepath.VolumeName(native) != "" || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		return "", apperr.Forbidden("Абсолютные пути запрещены: укажите путь относительно рабочей папки")
	}

	clean := filepath.Clean(native) // "a/../../etc" -> "../etc"
	full := filepath.Join(s.rootDir, clean)

	prefix := s.rootDir
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	if full != s.rootDir && !strings.HasPrefix(full, prefix) {
		return "", apperr.Forbidden("Доступ запрещён: путь выходит за пределы рабочей папки")
	}
	return clean, nil
}

// fsErr переводит ошибку файловой системы в ответ для клиента.
func (s *FileService) fsErr(rel string, err error) error {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return apperr.NotFound(fmt.Sprintf("Файл или папка не найдены: %s", toAPIPath(rel)))
	}
	// Сюда попадают: нет прав, симлинк наружу (os.Root: "path escapes from parent").
	s.log.Warn("file access denied", "path", toAPIPath(rel), "err", err)
	return apperr.Forbidden("Доступ к этому пути запрещён")
}

// List возвращает содержимое папки: сначала подпапки, потом файлы, по алфавиту.
func (s *FileService) List(_ context.Context, dir string) (model.DirListing, error) {
	rel, err := s.resolve(dir)
	if err != nil {
		return model.DirListing{}, err
	}
	f, err := s.root.Open(rel)
	if err != nil {
		return model.DirListing{}, s.fsErr(rel, err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return model.DirListing{}, s.fsErr(rel, err)
	}
	if !info.IsDir() {
		return model.DirListing{}, apperr.Validation("Указанный путь — файл, а не папка")
	}

	dirEntries, err := f.ReadDir(-1)
	if err != nil {
		return model.DirListing{}, s.fsErr(rel, err)
	}

	entries := make([]model.FileEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		childRel := filepath.Join(rel, de.Name())
		info, err := de.Info()
		if err != nil {
			continue // файл удалили, пока мы читали папку
		}
		// Для симлинков показываем то, на что они указывают, но только если
		// цель внутри рабочей папки (root.Stat не выпустит наружу).
		if info.Mode()&fs.ModeSymlink != 0 {
			if target, err := s.root.Stat(childRel); err == nil {
				info = target
			}
		}
		entry := model.FileEntry{
			Name:    de.Name(),
			Path:    toAPIPath(childRel),
			IsDir:   info.IsDir(),
			ModTime: info.ModTime().UTC(),
		}
		if !entry.IsDir {
			entry.Size = info.Size()
		}
		entries = append(entries, entry)
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	return model.DirListing{Dir: toAPIPath(rel), Entries: entries}, nil
}

// CheckFile проверяет, что путь ведёт к обычному файлу внутри рабочей папки,
// и возвращает нормализованный путь. Используется перед выдачей тикета.
func (s *FileService) CheckFile(p string) (string, error) {
	rel, err := s.resolve(p)
	if err != nil {
		return "", err
	}
	if rel == "." {
		return "", apperr.Validation("Параметр path обязателен: укажите путь к файлу")
	}
	// Stat ДО Open: открытие FIFO-файла заблокировалось бы навсегда.
	info, err := s.root.Stat(rel)
	if err != nil {
		return "", s.fsErr(rel, err)
	}
	if info.IsDir() {
		return "", apperr.Validation("Указанный путь — папка; скачать можно только файл")
	}
	if !info.Mode().IsRegular() {
		return "", apperr.Validation("Скачивать можно только обычные файлы")
	}
	return toAPIPath(rel), nil
}

// OpenForDownload открывает файл на чтение и пишет факт скачивания в аудит.
// Вызывающий обязан закрыть файл.
func (s *FileService) OpenForDownload(ctx context.Context, p string) (*os.File, fs.FileInfo, error) {
	apiPath, err := s.CheckFile(p)
	if err != nil {
		return nil, nil, err
	}
	rel := filepath.FromSlash(apiPath)
	f, err := s.root.Open(rel)
	if err != nil {
		return nil, nil, s.fsErr(rel, err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, s.fsErr(rel, err)
	}

	s.log.Info("file downloaded", "path", apiPath, "size", info.Size())
	s.audit.Record(ctx, model.AuditNoSession, model.ActionDownloadFile, apiPath)
	return f, info, nil
}

// Changes возвращает вывод `git status` для выбранной папки.
func (s *FileService) Changes(ctx context.Context, dir string) (model.GitChanges, error) {
	rel, err := s.resolve(dir)
	if err != nil {
		return model.GitChanges{}, err
	}
	info, err := s.root.Stat(rel) // заодно не даёт уйти по симлинку наружу
	if err != nil {
		return model.GitChanges{}, s.fsErr(rel, err)
	}
	if !info.IsDir() {
		return model.GitChanges{}, apperr.Validation("Указанный путь — файл, а не папка")
	}
	full := filepath.Join(s.rootDir, rel)

	// git выдаёт пути относительно корня репозитория, а API отдаёт их
	// относительно рабочей папки, поэтому сначала узнаём корень.
	top, err := s.git(ctx, full, "rev-parse", "--show-toplevel")
	if err != nil {
		return model.GitChanges{}, err
	}
	repoRoot := filepath.FromSlash(strings.TrimSpace(string(top)))
	if real, err := filepath.EvalSymlinks(repoRoot); err == nil {
		repoRoot = real
	}

	// --porcelain=v1: тот же формат, что у --short, но стабильный для парсинга;
	// -z: разделитель \0, имена с пробелами и кириллицей не экранируются;
	// -- .: только изменения внутри выбранной папки.
	out, err := s.git(ctx, full, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--", ".")
	if err != nil {
		return model.GitChanges{}, err
	}

	changes := []model.GitChange{}
	for _, c := range parsePorcelainZ(out) {
		c.Path = s.workspaceRel(repoRoot, c.Path)
		if c.OrigPath != "" {
			c.OrigPath = s.workspaceRel(repoRoot, c.OrigPath)
		}
		changes = append(changes, c)
	}
	return model.GitChanges{Dir: toAPIPath(rel), Changes: changes}, nil
}

// git запускает git в папке dir с «безопасными» настройками.
func (s *FileService) git(ctx context.Context, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()

	full := append([]string{
		"-C", dir,
		// Не брать блокировку index.lock: рабочая папка смонтирована :ro,
		// и записать в неё всё равно не выйдет.
		"--no-optional-locks",
		// Отключаем fsmonitor: в чужом .git/config через него можно
		// прописать произвольную команду, которая выполнится при git status.
		"-c", "core.fsmonitor=false",
	}, args...)

	stdout, stderr, err := s.run(ctx, s.gitBin, full...)
	if err == nil {
		return stdout, nil
	}
	msg := strings.TrimSpace(string(stderr))
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return nil, apperr.Unavailable("git_unavailable", "git не установлен на сервере", err)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return nil, apperr.Unavailable("git_timeout", "git не ответил вовремя", err)
	case strings.Contains(msg, "not a git repository"):
		return nil, apperr.New(apperr.KindValidation, "not_git_repository", "Папка не является git-репозиторием")
	case strings.Contains(msg, "dubious ownership"):
		return nil, apperr.Unavailable("git_unavailable",
			"git отказался читать репозиторий: владелец папки не совпадает с пользователем сервиса (safe.directory)", err)
	default:
		return nil, fmt.Errorf("git %s failed: %w: %s", args[0], err, msg)
	}
}

// workspaceRel переводит путь «от корня репозитория» в путь «от рабочей папки».
func (s *FileService) workspaceRel(repoRoot, repoPath string) string {
	abs := filepath.Join(repoRoot, filepath.FromSlash(repoPath))
	rel, err := filepath.Rel(s.rootDir, abs)
	if err != nil {
		return repoPath
	}
	return toAPIPath(rel)
}

// parsePorcelainZ разбирает вывод `git status --porcelain=v1 -z`.
// Формат записи: "XY путь\0", а для переименований: "XY новый\0старый\0".
func parsePorcelainZ(out []byte) []model.GitChange {
	parts := strings.Split(string(out), "\x00")
	var changes []model.GitChange
	for i := 0; i < len(parts); i++ {
		p := parts[i]
		if len(p) < 4 {
			continue
		}
		c := model.GitChange{Status: p[:2], Path: p[3:]}
		if (p[0] == 'R' || p[0] == 'C') && i+1 < len(parts) {
			c.OrigPath = parts[i+1]
			i++
		}
		changes = append(changes, c)
	}
	return changes
}

// toAPIPath: внутренний путь -> вид для API (через «/», корень = "").
func toAPIPath(rel string) string {
	if rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}
