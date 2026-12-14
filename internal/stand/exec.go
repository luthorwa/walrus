// Package stand управляет жизненным циклом лабораторного стенда Walrus:
// разворачивает встроенные deploy-ассеты, проверяет Docker, запускает и
// останавливает compose-проект, ждёт готовности и собирает статус.
package stand

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
)

var (
	ErrDockerCLI          = errors.New("docker CLI не найден")
	ErrDockerUnavailable  = errors.New("Docker недоступен")
	ErrComposeUnavailable = errors.New("docker compose недоступен")
)

// CommandRunner абстрагирует запуск docker/docker compose, чтобы lifecycle
// можно было проверять без реального Docker.
type CommandRunner interface {
	Run(ctx context.Context, dir string, stdout, stderr io.Writer, name string, args ...string) error
	Capture(ctx context.Context, dir, name string, args ...string) (stdout, stderr string, err error)
}

type OSCommandRunner struct{}

func (OSCommandRunner) Run(ctx context.Context, dir string, stdout, stderr io.Writer, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}

func (OSCommandRunner) Capture(ctx context.Context, dir, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	return outBuf.String(), errBuf.String(), err
}
