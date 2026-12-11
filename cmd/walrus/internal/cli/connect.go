package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// standNodes - короткие имена узлов стенда и их контейнеры. Порядок задаёт
// текст ошибки и справку, поэтому это срез, а не map.
var standNodes = []struct {
	short     string
	container string
}{
	{"pg1", "walrus-pg1"},
	{"pg2", "walrus-pg2"},
	{"pg3", "walrus-pg3"},
	{"dcs1", "walrus-dcs1"},
	{"dcs2", "walrus-dcs2"},
	{"dcs3", "walrus-dcs3"},
	{"haproxy", "walrus-haproxy"},
	{"pgbouncer", "walrus-pgbouncer"},
	{"web", "walrus-web"},
}

// connectShell - команда по умолчанию внутри контейнера. bash есть во всех
// образах стенда; произвольную команду можно передать после "--".
const connectShell = "bash"

// newConnectCommand открывает интерактивную оболочку в контейнере стенда,
// чтобы не набирать docker exec -it walrus-pg1 bash вручную.
func newConnectCommand(opts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "connect <узел> [-- команда...]",
		Short: "Открыть shell в контейнере стенда",
		Long: `Открывает интерактивный shell в контейнере стенда.

Узлы: pg1, pg2, pg3, dcs1, dcs2, dcs3, haproxy, pgbouncer, web.
Можно передать полное имя контейнера (walrus-pg1) и команду после "--":

  walrus connect pg1
  walrus connect pg1 -- psql -U postgres
  walrus connect pgbouncer -- psql -d pgbouncer`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			container, err := resolveStandNode(args[0])
			if err != nil {
				return err
			}
			return runConnect(cmd.Context(), container, args[1:], opts.in, cmd.OutOrStdout(), opts.errOut)
		},
	}
}

// resolveStandNode переводит короткое имя узла в имя контейнера. Полное имя
// walrus-… принимается как есть: так команда работает и для нестандартного
// compose-проекта.
func resolveStandNode(target string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(target))
	if name == "" {
		return "", fmt.Errorf("не указан узел")
	}
	for _, node := range standNodes {
		if name == node.short {
			return node.container, nil
		}
	}
	if strings.HasPrefix(name, "walrus-") {
		return name, nil
	}
	shorts := make([]string, 0, len(standNodes))
	for _, node := range standNodes {
		shorts = append(shorts, node.short)
	}
	return "", fmt.Errorf("неизвестный узел %q; доступны: %s или полное имя контейнера walrus-…",
		target, strings.Join(shorts, ", "))
}

// connectArgs собирает аргументы docker exec. TTY запрашивается только когда
// stdin действительно терминал: в пайпе и CI флаг -t ломает запуск.
func connectArgs(container string, tty bool, command []string) []string {
	execArgs := []string{"exec"}
	if tty {
		execArgs = append(execArgs, "-it")
	} else {
		execArgs = append(execArgs, "-i")
	}
	execArgs = append(execArgs, container)
	if len(command) == 0 {
		command = []string{connectShell}
	}
	return append(execArgs, command...)
}

func runConnect(ctx context.Context, container string, command []string, in io.Reader, out, errOut io.Writer) error {
	dockerPath, err := exec.LookPath("docker")
	if err != nil {
		return fmt.Errorf("docker не найден в PATH: установите Docker CLI; " +
			"на macOS добавьте /Applications/Docker.app/Contents/Resources/bin в PATH")
	}
	if err := checkStandContainer(ctx, dockerPath, container); err != nil {
		return err
	}

	cmd := exec.CommandContext(ctx, dockerPath, connectArgs(container, stdinIsTerminal(), command)...)
	cmd.Stdin = in
	cmd.Stdout = out
	cmd.Stderr = errOut
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return fmt.Errorf("docker exec %s: %w", container, err)
		}
		return err
	}
	return nil
}

// checkStandContainer даёт понятную ошибку вместо "No such container", если
// стенд не поднят. Сам docker exec всё равно останется источником истины.
func checkStandContainer(ctx context.Context, dockerPath, container string) error {
	cmd := exec.CommandContext(ctx, dockerPath, "inspect", "--format", "{{.State.Running}}", container)
	raw, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("контейнер %s недоступен: проверьте `docker compose ps`, поднимите стенд `docker compose up -d` или пересоздайте `walrus reset`", container)
	}
	if strings.TrimSpace(string(raw)) != "true" {
		return fmt.Errorf("контейнер %s остановлен: поднимите стенд `docker compose up -d` или пересоздайте `walrus reset`", container)
	}
	return nil
}

func stdinIsTerminal() bool {
	// os.ModeCharDevice мало: /dev/null тоже char-устройство, а docker exec -t
	// на нём падает с "the input device is not a TTY".
	return term.IsTerminal(int(os.Stdin.Fd()))
}
