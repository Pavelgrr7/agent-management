package service

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"claude-mgmt/internal/apperr"
)

// fakeTmux — подменяет запуск tmux: запоминает аргументы и отдаёт заготовленный ответ.
type fakeTmux struct {
	calls  [][]string
	stdout string
	stderr string
	err    error
}

func (f *fakeTmux) run(_ context.Context, name string, args ...string) ([]byte, []byte, error) {
	f.calls = append(f.calls, append([]string{name}, args...))
	return []byte(f.stdout), []byte(f.stderr), f.err
}

func newTestSessions(ft *fakeTmux) (*SessionService, *fakeAudit) {
	audit := &fakeAudit{}
	s := NewSessionService("tmux", "", ft.run, audit, discardLog)
	s.enterDelay = 0
	return s, audit
}

func TestSessionNameValidation(t *testing.T) {
	ft := &fakeTmux{}
	s, _ := newTestSessions(ft)

	bad := []string{"", "a b", "../x", "name;rm", "$(id)", "имя", strings.Repeat("a", 65), "a:b", "a.b"}
	for _, name := range bad {
		if err := s.SendKey(context.Background(), name, "Enter"); kindOf(err) != apperr.KindValidation {
			t.Errorf("name %q: want 400, got %v", name, err)
		}
	}
	if len(ft.calls) != 0 {
		t.Fatalf("tmux must not be called for invalid names, got %v", ft.calls)
	}
}

func TestSendKey_Whitelist(t *testing.T) {
	ft := &fakeTmux{}
	s, audit := newTestSessions(ft)

	if err := s.SendKey(context.Background(), "claude", "C-d"); kindOf(err) != apperr.KindValidation {
		t.Fatalf("C-d is not whitelisted: want 400, got %v", err)
	}
	if err := s.SendKey(context.Background(), "claude", "C-c"); err != nil {
		t.Fatal(err)
	}
	want := "tmux send-keys -t =claude: C-c"
	if got := strings.Join(ft.calls[0], " "); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if len(audit.entries) != 1 || audit.entries[0] != [3]string{"claude", "SEND_KEY", "C-c"} {
		t.Errorf("audit = %v", audit.entries)
	}
}

func TestSendText_LiteralThenEnter(t *testing.T) {
	ft := &fakeTmux{}
	s, audit := newTestSessions(ft)

	text := "-rf; echo $(whoami) `id` | cat;"
	if err := s.SendText(context.Background(), "my-agent_1", text); err != nil {
		t.Fatal(err)
	}
	if len(ft.calls) != 2 {
		t.Fatalf("want 2 tmux calls (text + Enter), got %v", ft.calls)
	}
	// Текст — ОДИН аргумент после "-l --": shell не участвует, «;» в конце экранирован.
	wantText := []string{"tmux", "send-keys", "-t", "=my-agent_1:", "-l", "--", "-rf; echo $(whoami) `id` | cat\\;"}
	if strings.Join(ft.calls[0], "\x00") != strings.Join(wantText, "\x00") {
		t.Errorf("text call = %q", ft.calls[0])
	}
	if got := strings.Join(ft.calls[1], " "); got != "tmux send-keys -t =my-agent_1: Enter" {
		t.Errorf("enter call = %q", got)
	}
	if len(audit.entries) != 1 || audit.entries[0][2] != text {
		t.Errorf("audit must store original text: %v", audit.entries)
	}
}

func TestSendText_LongTextIsChunked(t *testing.T) {
	ft := &fakeTmux{}
	s, _ := newTestSessions(ft)

	text := strings.Repeat("ж", 5000) // 10 000 байт в UTF-8
	if err := s.SendText(context.Background(), "a", text); err != nil {
		t.Fatal(err)
	}
	var joined strings.Builder
	for _, c := range ft.calls[:len(ft.calls)-1] {
		chunk := c[len(c)-1]
		if len(chunk) > sendChunkBytes {
			t.Errorf("chunk too big: %d bytes", len(chunk))
		}
		joined.WriteString(chunk)
	}
	if joined.String() != text {
		t.Error("chunks must reassemble into the original text without broken runes")
	}
}

func TestEscapeTmuxArg(t *testing.T) {
	cases := map[string]string{
		"abc":    "abc",
		"abc;":   `abc\;`,
		";":      `\;`,
		`abc\;`:  `abc\\;`,
		"a;b":    "a;b",
		"a; b; ": "a; b; ",
	}
	for in, want := range cases {
		if got := escapeTmuxArg(in); got != want {
			t.Errorf("escapeTmuxArg(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTmuxErrorMapping(t *testing.T) {
	exitErr := errors.New("exit status 1")
	cases := []struct {
		name   string
		stderr string
		err    error
		want   apperr.Kind
	}{
		{"no binary", "", &exec.Error{Name: "tmux", Err: exec.ErrNotFound}, apperr.KindUnavailable},
		{"no server", "no server running on /tmp/tmux-1000/default", exitErr, apperr.KindNotFound},
		{"no socket", "error connecting to /tmp/tmux-1000/default (No such file or directory)", exitErr, apperr.KindNotFound},
		{"no session", "can't find session: ghost", exitErr, apperr.KindNotFound},
		{"permission", "error connecting to /tmp/tmux-1000/default (Permission denied)", exitErr, apperr.KindUnavailable},
		{"unknown", "something weird", exitErr, apperr.KindInternal},
	}
	for _, tc := range cases {
		ft := &fakeTmux{stderr: tc.stderr, err: tc.err}
		s, _ := newTestSessions(ft)
		_, err := s.Capture(context.Background(), "ghost", 10)
		if kindOf(err) != tc.want {
			t.Errorf("%s: want kind %v, got %v", tc.name, tc.want, err)
		}
	}
}

func TestList_NoServerMeansEmpty(t *testing.T) {
	ft := &fakeTmux{stderr: "no server running on /tmp/tmux-1000/default", err: errors.New("exit status 1")}
	s, _ := newTestSessions(ft)
	got, err := s.List(context.Background())
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("want empty list, got %v %v", got, err)
	}
}

func TestList_Parse(t *testing.T) {
	ft := &fakeTmux{stdout: "zeta\t2\t0\nalpha\t1\t1\n"}
	s, _ := newTestSessions(ft)
	got, err := s.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "alpha" || !got[0].Attached || got[1].Windows != 2 || got[1].Attached {
		t.Fatalf("unexpected: %+v", got)
	}
}

func TestCapture(t *testing.T) {
	ft := &fakeTmux{stdout: "line1\n\x1b[31mline2\x1b[0m\nline3\n\n\x1b[0m\n   \n"}
	s, _ := newTestSessions(ft)

	scr, err := s.Capture(context.Background(), "claude", 2)
	if err != nil {
		t.Fatal(err)
	}
	if scr.Content != "\x1b[31mline2\x1b[0m\nline3" || scr.Lines != 2 {
		t.Errorf("content = %q (%d lines)", scr.Content, scr.Lines)
	}
	if got := strings.Join(ft.calls[0], " "); got != "tmux capture-pane -p -e -t =claude: -S -2" {
		t.Errorf("args = %q", got)
	}

	for _, n := range []int{0, -1, ScreenLinesMax + 1} {
		if _, err := s.Capture(context.Background(), "claude", n); kindOf(err) != apperr.KindValidation {
			t.Errorf("lines=%d: want 400, got %v", n, err)
		}
	}
}

func TestCustomSocket(t *testing.T) {
	ft := &fakeTmux{}
	s := NewSessionService("tmux", "/run/tmux.sock", ft.run, &fakeAudit{}, discardLog)
	_, _ = s.List(context.Background())
	if got := strings.Join(ft.calls[0][:3], " "); got != "tmux -S /run/tmux.sock" {
		t.Errorf("socket flag missing: %q", got)
	}
}
