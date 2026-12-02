package service

import (
	"bytes"
	"context"
	"os/exec"
	"time"
)

// CommandRunner запускает внешнюю программу и возвращает её stdout и stderr.
// Это тип-функция: в проде используется ExecRunner, а в тестах подставляется
// фейк, который запоминает аргументы и ничего не запускает.
type CommandRunner func(ctx context.Context, name string, args ...string) (stdout, stderr []byte, err error)

// ExecRunner — настоящая реализация на os/exec.
//
// ВАЖНО: exec.CommandContext запускает программу напрямую, без shell.
// Каждый аргумент передаётся процессу как есть, отдельным элементом argv,
// поэтому символы вроде ; | $() ` в тексте промпта не интерпретируются,
// и shell-инъекция невозможна. Именно поэтому в коде нигде нет `sh -c`.
func ExecRunner(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// Если по таймауту процесс убит, но его потомки держат stdout открытым,
	// Wait не зависнет дольше WaitDelay.
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}
