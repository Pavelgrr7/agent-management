package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"claude-mgmt/internal/apperr"
)

// fakeAudit запоминает записи аудита вместо записи в БД.
type fakeAudit struct {
	entries [][3]string
}

func (f *fakeAudit) Record(_ context.Context, session, action, payload string) {
	f.entries = append(f.entries, [3]string{session, action, payload})
}

var discardLog = slog.New(slog.NewTextHandler(io.Discard, nil))

func kindOf(err error) apperr.Kind {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae.Kind
	}
	return apperr.KindInternal
}

// newTestWorkspace создаёт структуру:
//
//	tmp/secret.txt            <- ВНЕ рабочей папки
//	tmp/ws/README.md
//	tmp/ws/project/main.go
func newTestWorkspace(t *testing.T) (*FileService, *fakeAudit, string) {
	t.Helper()
	base := t.TempDir()
	ws := filepath.Join(base, "ws")
	must(t, os.MkdirAll(filepath.Join(ws, "project"), 0o755))
	must(t, os.WriteFile(filepath.Join(ws, "README.md"), []byte("hello"), 0o644))
	must(t, os.WriteFile(filepath.Join(ws, "project", "main.go"), []byte("package main"), 0o644))
	must(t, os.WriteFile(filepath.Join(base, "secret.txt"), []byte("TOP SECRET"), 0o644))

	audit := &fakeAudit{}
	fs, err := NewFileService(ws, "git", ExecRunner, audit, discardLog)
	must(t, err)
	t.Cleanup(func() { fs.Close() })
	return fs, audit, base
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestResolve_PathTraversalIsForbidden(t *testing.T) {
	fs, _, _ := newTestWorkspace(t)

	forbidden := []string{
		"../../etc/passwd",
		"../secret.txt",
		"project/../../secret.txt",
		"/etc/passwd",
		`\Windows\win.ini`,
	}
	if runtime.GOOS == "windows" {
		forbidden = append(forbidden, `..\secret.txt`, `C:\Windows\win.ini`)
	}
	for _, p := range forbidden {
		if _, err := fs.resolve(p); kindOf(err) != apperr.KindForbidden {
			t.Errorf("resolve(%q): want 403 Forbidden, got %v", p, err)
		}
	}
}

func TestResolve_AllowedPaths(t *testing.T) {
	fs, _, _ := newTestWorkspace(t)

	cases := map[string]string{
		"":                       ".",
		".":                      ".",
		"project":                "project",
		"project/./main.go":      filepath.FromSlash("project/main.go"),
		"project/../README.md":   "README.md",
		"  README.md  ":          "README.md",
		"project/sub/../main.go": filepath.FromSlash("project/main.go"),
	}
	for in, want := range cases {
		got, err := fs.resolve(in)
		if err != nil || got != want {
			t.Errorf("resolve(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestCheckFile(t *testing.T) {
	fs, _, _ := newTestWorkspace(t)

	if p, err := fs.CheckFile("project/main.go"); err != nil || p != "project/main.go" {
		t.Errorf("CheckFile(existing) = %q, %v", p, err)
	}
	if _, err := fs.CheckFile("nope.txt"); kindOf(err) != apperr.KindNotFound {
		t.Errorf("missing file: want 404, got %v", err)
	}
	if _, err := fs.CheckFile("project"); kindOf(err) != apperr.KindValidation {
		t.Errorf("directory: want 400, got %v", err)
	}
	if _, err := fs.CheckFile(""); kindOf(err) != apperr.KindValidation {
		t.Errorf("empty path: want 400, got %v", err)
	}
	if _, err := fs.CheckFile("README.md/x"); kindOf(err) != apperr.KindNotFound {
		t.Errorf("file used as dir: want 404, got %v", err)
	}
}

// Самый коварный случай: симлинк ВНУТРИ рабочей папки, указывающий НАРУЖУ.
// Проверка префикса его пропускает, а os.Root должен остановить.
func TestSymlinkEscapeIsBlocked(t *testing.T) {
	fs, _, base := newTestWorkspace(t)

	link := filepath.Join(fs.rootDir, "evil")
	if err := os.Symlink(filepath.Join(base, "secret.txt"), link); err != nil {
		t.Skipf("cannot create symlink here (on Windows needs Developer Mode): %v", err)
	}

	if _, err := fs.CheckFile("evil"); kindOf(err) != apperr.KindForbidden {
		t.Fatalf("symlink escape: want 403, got %v", err)
	}
	if _, _, err := fs.OpenForDownload(context.Background(), "evil"); kindOf(err) != apperr.KindForbidden {
		t.Fatalf("symlink escape on open: want 403, got %v", err)
	}
}

func TestOpenForDownload_WritesAudit(t *testing.T) {
	fs, audit, _ := newTestWorkspace(t)

	f, info, err := fs.OpenForDownload(context.Background(), "project/main.go")
	must(t, err)
	defer f.Close()

	data, _ := io.ReadAll(f)
	if string(data) != "package main" || info.Name() != "main.go" {
		t.Errorf("unexpected file: %q %q", info.Name(), data)
	}
	if len(audit.entries) != 1 || audit.entries[0] != [3]string{"-", "DOWNLOAD_FILE", "project/main.go"} {
		t.Errorf("audit = %v", audit.entries)
	}
}

func TestList(t *testing.T) {
	fs, _, _ := newTestWorkspace(t)

	l, err := fs.List(context.Background(), "")
	must(t, err)
	if len(l.Entries) != 2 || !l.Entries[0].IsDir || l.Entries[0].Name != "project" || l.Entries[1].Name != "README.md" {
		t.Fatalf("dirs must go first: %+v", l.Entries)
	}
	if l.Entries[1].Size != 5 || l.Entries[1].Path != "README.md" {
		t.Errorf("README entry: %+v", l.Entries[1])
	}

	if _, err := fs.List(context.Background(), "../"); kindOf(err) != apperr.KindForbidden {
		t.Errorf("list outside: want 403, got %v", err)
	}
	if _, err := fs.List(context.Background(), "README.md"); kindOf(err) != apperr.KindValidation {
		t.Errorf("list file: want 400, got %v", err)
	}
}

func TestParsePorcelainZ(t *testing.T) {
	out := []byte(" M cmd/main.go\x00?? new file.txt\x00R  new.go\x00old.go\x00A  Привет.md\x00")
	got := parsePorcelainZ(out)
	if len(got) != 4 {
		t.Fatalf("want 4 changes, got %+v", got)
	}
	if got[0].Status != " M" || got[0].Path != "cmd/main.go" {
		t.Errorf("modified: %+v", got[0])
	}
	if got[1].Status != "??" || got[1].Path != "new file.txt" {
		t.Errorf("untracked with space: %+v", got[1])
	}
	if got[2].Status != "R " || got[2].Path != "new.go" || got[2].OrigPath != "old.go" {
		t.Errorf("rename: %+v", got[2])
	}
	if got[3].Path != "Привет.md" {
		t.Errorf("unicode: %+v", got[3])
	}
}
