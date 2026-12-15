package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/luthorwa/walrus/internal/docker"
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
	{"dcs1", dcs1Container},
	{"dcs2", "walrus-dcs2"},
	{"dcs3", "walrus-dcs3"},
	{"etcd", dcs1Container},
	{"patroni", "walrus-pg1"},
	{"haproxy", "walrus-haproxy"},
	{"pgbouncer", pgbouncerContainer},
	{"web", "walrus-web"},
}

// connectShell - команда по умолчанию внутри контейнера. bash есть во всех
// образах стенда; произвольную команду можно передать после "--".
const connectShell = "bash"

// dcs1Container - контейнер первого etcd. Псевдо-узел etcd запускает в нём
// клиент, который опрашивает все три члена кластера сразу.
const dcs1Container = "walrus-dcs1"

// etcdAlias - псевдо-узел для обзора etcd-кластера. Это не отдельный сервер:
// команда выполняется в dcs1, но смотрит dcs1, dcs2 и dcs3.
const etcdAlias = "etcd"

// patroniAlias - псевдо-узел для обзора кластера Patroni. Контейнер выбирается
// по текущему лидеру, а не фиксируется заранее.
const patroniAlias = "patroni"

// haproxyAlias - короткое имя единственного контейнера HAProxy. Для него
// connect по умолчанию печатает компактную сводку бэкендов.
const haproxyAlias = "haproxy"

// pgbouncerContainer - контейнер пула. Для него connect открывает admin-консоль
// psql, а не bash: SHOW POOLS/CLIENTS/STATS и RELOAD — основной сценарий работы
// с пулом, а shell остаётся доступен как `walrus connect pgbouncer -- bash`.
const pgbouncerContainer = "walrus-pgbouncer"

// Учётные данные admin-консоли PgBouncer заданы в docker-compose.yml. Пароль
// передаётся в docker exec: auth_type=scram-sha-256, и любой psql внутри
// контейнера иначе спросит его вручную.
const (
	pgbouncerAdminUser     = "walrus_admin"
	pgbouncerAdminPassword = "walrus_admin"
	pgbouncerPort          = "6432"
)

// newConnectCommand открывает интерактивную оболочку в контейнере стенда,
// чтобы не набирать docker exec -it walrus-pg1 bash вручную.
func newConnectCommand(opts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "connect <узел> [-- команда...]",
		Short: "Открыть shell в контейнере стенда",
		Long: `Открывает интерактивный shell в контейнере стенда.

Узлы: pg1, pg2, pg3, dcs1, dcs2, dcs3, etcd, patroni, haproxy, pgbouncer, web.
Можно передать полное имя контейнера (walrus-pg1) и команду после "--".
Перед запуском печатается короткая команда вида
docker exec -it <контейнер> <команда>; для etcd и patroni это просто bash.
Для pgbouncer без "--" открывается admin-консоль psql
(SHOW POOLS, RELOAD), а не bash. Псевдо-узел etcd находит текущего лидера,
открывает shell в нём и сразу печатает статус всех трёх членов. Псевдо-узел
patroni находит лидера Patroni и печатает patronictl list. Если лидер
не определён, обе команды остаются на резервном узле и пишут об этом.
Shell стартует в каталоге роли: pgN — /var/lib/postgresql, dcsN —
/var/lib/dcs, pgbouncer — /etc/pgbouncer, haproxy — /etc/haproxy,
web — /app:

  walrus connect pg1
  walrus connect pg1 -- psql -U postgres
  walrus connect pgbouncer
  walrus connect pgbouncer -- bash
  walrus connect pgbouncer -- psql -h 127.0.0.1 -p 6432 -U walrus_admin -d pgbouncer -c 'SHOW POOLS;'
  walrus connect etcd
  walrus connect patroni
  walrus connect dcs1 -- etcdctl endpoint health`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			container, env, command, err := connectInvocation(args[0], args[1:])
			if err != nil {
				return err
			}
			if isEtcdTarget(args[0]) {
				if dockerPath, lookErr := findDockerCLI(); lookErr == nil {
					leader, ok := etcdLeaderContainer(cmd.Context(), dockerPath)
					if ok {
						container = leader
						env = connectEnv(container)
					}
					if len(args) == 1 {
						// Команда по умолчанию содержит подсказку о текущем узле.
						command = connectCommand(args[0], container, ok)
					}
				}
			} else if isPatroniTarget(args[0]) {
				if dockerPath, lookErr := findDockerCLI(); lookErr == nil {
					target, ok := patroniConnectContainer(cmd.Context(), dockerPath)
					if target != "" {
						container = target
						env = connectEnv(container)
					}
					if len(args) == 1 {
						command = connectCommand(args[0], container, ok)
					}
				}
			}
			return runConnect(cmd.Context(), container, env, command,
				opts.in, cmd.OutOrStdout(), opts.errOut)
		},
	}
}

// connectInvocation собирает всё, что нужно docker exec: контейнер, окружение
// и команду. Вынесено из RunE, чтобы явная команда после "--" и значения по
// умолчанию проверялись без запуска Docker.
func connectInvocation(target string, args []string) (string, []string, []string, error) {
	container, err := resolveStandNode(target)
	if err != nil {
		return "", nil, nil, err
	}
	command := args
	if len(command) == 0 {
		command = connectCommand(target, container, false)
	}
	return container, connectEnv(container), command, nil
}

// isEtcdTarget - псевдо-узел, а не конкретный контейнер. Только для него
// ищем текущего лидера: dcs1/2/3 — это явный выбор пользователя.
func isEtcdTarget(target string) bool {
	return strings.EqualFold(strings.TrimSpace(target), etcdAlias)
}

func isPatroniTarget(target string) bool {
	return strings.EqualFold(strings.TrimSpace(target), patroniAlias)
}

func isHAProxyTarget(target string) bool {
	return strings.EqualFold(strings.TrimSpace(target), haproxyAlias)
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

// connectCommand выбирает команду по умолчанию. Для pgbouncer это admin-консоль
// psql, для etcd — статус всех трёх членов, для patroni — patronictl list.
// leaderKnown показывает, удалось ли определить лидера: от этого зависит
// подсказка о текущем узле. Явная команда после "--" всегда важнее.
func connectCommand(target, container string, leaderKnown bool) []string {
	if isEtcdTarget(target) {
		node := strings.TrimPrefix(container, "walrus-")
		leaderNote := "лидер etcd"
		if !leaderKnown {
			leaderNote = "лидер etcd не определён"
		}
		return []string{
			"bash", "-lc",
			"echo 'ENDPOINT, VERSION, IS_LEADER, IS_LEARNER, TERM, INDEX, APPLIED'; " +
				"etcdctl --endpoints=http://dcs1:2379,http://dcs2:2379,http://dcs3:2379 " +
				"--command-timeout=3s endpoint status | cut -d, -f1,3,5-9; " +
				"echo; echo 'Отдельный узел: exit, затем walrus connect dcs1 (dcs2, dcs3).'; " +
				"echo; echo 'Сейчас подключен к " + node + " (" + leaderNote + ").'; " +
				"exec bash",
		}
	}
	if isPatroniTarget(target) {
		node := strings.TrimPrefix(container, "walrus-")
		leaderNote := "лидер Patroni"
		if !leaderKnown {
			leaderNote = "лидер Patroni не определён"
		}
		return []string{
			"bash", "-c",
			"echo 'Кластер Patroni:'; timeout 5 patronictl list || true; " +
				"echo; echo 'Отдельный узел: exit, затем walrus connect pg1 (pg2, pg3).'; " +
				"echo; echo 'Сейчас подключен к " + node + " (" + leaderNote + ").'; " +
				"exec bash",
		}
	}
	if isHAProxyTarget(target) {
		return []string{
			"bash", "-c",
			"echo 'HAProxy backends:'; " +
				"curl -s 'http://127.0.0.1:7000/;csv' | awk -F, '" +
				"$1==\"walrus_primary\" && $2 ~ /^pg[0-9]+$/ {printf \"primary   %-3s %s\\n\",$2,$18} " +
				"$1==\"walrus_replicas\" && $2 ~ /^pg[0-9]+$/ {printf \"replicas  %-3s %s\\n\",$2,$18}' ; " +
				"echo; echo 'Чистая оболочка: exit, затем walrus connect haproxy -- bash.'; " +
				"exec bash",
		}
	}
	if container == pgbouncerContainer {
		return []string{
			"psql", "-X",
			"-h", "127.0.0.1",
			"-p", pgbouncerPort,
			"-U", pgbouncerAdminUser,
			"-d", "pgbouncer",
			// Широкий SHOW POOLS в обычной таблице переносится по буквам.
			// expanded=auto включает \x только когда строка не влезает.
			"-P", "expanded=auto",
		}
	}
	return []string{connectShell}
}

// etcdStatusMember - минимальная часть `etcdctl endpoint status -w json`,
// нужная, чтобы найти лидера.
type etcdStatusMember struct {
	Endpoint string `json:"Endpoint"`
	Status   struct {
		Header struct {
			MemberID uint64 `json:"member_id"`
		} `json:"header"`
		Leader uint64 `json:"leader"`
	} `json:"Status"`
}

// etcdLeaderContainer ищет текущего лидера etcd и переводит его endpoint в имя
// контейнера. Если кворума нет или лидер не определён, возвращает false:
// вызывающий останется на dcs1 и покажет это в подсказке.
func etcdLeaderContainer(ctx context.Context, dockerPath string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	for _, container := range []string{"walrus-dcs1", "walrus-dcs2", "walrus-dcs3"} {
		out, _ := exec.CommandContext(ctx, dockerPath,
			"exec", container, "etcdctl",
			"--endpoints=http://dcs1:2379,http://dcs2:2379,http://dcs3:2379",
			"--command-timeout=2s", "endpoint", "status", "--write-out=json").Output()
		if leader, ok := etcdLeaderFromJSON(out); ok {
			return leader, true
		}
	}
	return "", false
}

func etcdLeaderFromJSON(raw []byte) (string, bool) {
	var members []etcdStatusMember
	if err := json.Unmarshal(raw, &members); err != nil {
		return "", false
	}
	for _, m := range members {
		if m.Status.Leader == 0 || m.Status.Leader != m.Status.Header.MemberID {
			continue
		}
		u, err := url.Parse(m.Endpoint)
		if err != nil || u.Hostname() == "" {
			continue
		}
		return "walrus-" + u.Hostname(), true
	}
	return "", false
}

// patroniListMember - минимальная часть `patronictl list -f json`.
type patroniListMember struct {
	Member string `json:"Member"`
	Role   string `json:"Role"`
}

// patroniConnectContainer находит лидера Patroni и возвращает контейнер для
// shell. Если лидера нет, но какой-то узел отвечает, возвращает его и false:
// shell всё равно полезен для разбора. Если не отвечает никто, вызывающий
// останется на дефолтном pg1.
func patroniConnectContainer(ctx context.Context, dockerPath string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	first := ""
	for _, container := range []string{"walrus-pg1", "walrus-pg2", "walrus-pg3"} {
		out, _ := exec.CommandContext(ctx, dockerPath,
			"exec", container, "timeout", "5", "patronictl", "list", "-f", "json").Output()
		if len(out) == 0 {
			continue
		}
		if first == "" {
			first = container
		}
		if leader, ok := patroniLeaderFromJSON(out); ok {
			return leader, true
		}
	}
	if first != "" {
		return first, false
	}
	return "", false
}

func patroniLeaderFromJSON(raw []byte) (string, bool) {
	var members []patroniListMember
	if err := json.Unmarshal(raw, &members); err != nil {
		return "", false
	}
	for _, m := range members {
		if strings.EqualFold(m.Role, "Leader") && m.Member != "" {
			return "walrus-" + m.Member, true
		}
	}
	return "", false
}

// connectWorkdir задаёт стартовый каталог shell по роли контейнера. Общий
// образ имеет WORKDIR /var/lib/postgresql, поэтому без этого dcs, pgbouncer и
// haproxy выглядят так, будто в них работает PostgreSQL.
func connectWorkdir(container string) string {
	switch container {
	case pgbouncerContainer:
		return "/etc/pgbouncer"
	case "walrus-haproxy":
		return "/etc/haproxy"
	case "walrus-dcs1", "walrus-dcs2", "walrus-dcs3":
		return "/var/lib/dcs"
	case "walrus-web":
		return "/app"
	}
	return ""
}

// displayConnectCommand печатает только суть docker exec: контейнер и команду.
// Флаги -e, пароли и длинный bash -lc <скрипт> в вывод не попадают: для etcd
// достаточно показать, что открывается shell в контейнере лидера.
func displayConnectCommand(container, workdir string, command []string) string {
	display := command
	if len(display) >= 2 && display[0] == "bash" && (display[1] == "-lc" || display[1] == "-c") {
		display = display[:1]
	}
	args := []string{"docker", "exec", "-it"}
	if workdir != "" {
		args = append(args, "-w", workdir)
	}
	args = append(args, container)
	args = append(args, display...)
	for i := range args {
		args[i] = shellQuote(args[i])
	}
	return strings.Join(args, " ")
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			continue
		}
		if !strings.ContainsRune("_-=/:.,@%+", r) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	// Для скриптов с одинарными кавычками (bash -lc ...) двойные кавычки
	// читаются гораздо лучше, чем '\''. Экранируем только спецсимволы $, `, \ и ".
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		replacer := strings.NewReplacer(
			`\`, `\\`,
			`"`, `\"`,
			`$`, `\$`,
			"`", "\\`",
		)
		return `"` + replacer.Replace(s) + `"`
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// connectEnv возвращает переменные окружения для docker exec. Пароль нужен
// только PgBouncer: остальным узлам psql-пароль задаёт окружение образа, а
// лишние переменные в контейнер не пробрасываем. PSQL_PAGER=cat отключает
// пейджер: широкий SHOW POOLS иначе открывается на весь экран и ждёт q.
func connectEnv(container string) []string {
	if container == pgbouncerContainer {
		return []string{
			"PGPASSWORD=" + pgbouncerAdminPassword,
			"PSQL_PAGER=cat",
		}
	}
	return nil
}

// connectArgs собирает аргументы docker exec. TTY запрашивается только когда
// stdin действительно терминал: в пайпе и CI флаг -t ломает запуск.
func connectArgs(container string, tty bool, workdir string, env, command []string) []string {
	execArgs := []string{"exec"}
	if tty {
		execArgs = append(execArgs, "-it")
	} else {
		execArgs = append(execArgs, "-i")
	}
	if workdir != "" {
		execArgs = append(execArgs, "-w", workdir)
	}
	for _, kv := range env {
		execArgs = append(execArgs, "-e", kv)
	}
	execArgs = append(execArgs, container)
	return append(execArgs, command...)
}

var macDockerDesktopPath = "/Applications/Docker.app/Contents/Resources/bin/docker"

func findDockerCLI() (string, error) {
	if p, err := exec.LookPath("docker"); err == nil {
		return p, nil
	}
	if runtime.GOOS == "darwin" && macDockerDesktopPath != "" {
		if st, err := os.Stat(macDockerDesktopPath); err == nil && !st.IsDir() {
			dir := filepath.Dir(macDockerDesktopPath)
			cur := os.Getenv("PATH")
			found := false
			for _, p := range filepath.SplitList(cur) {
				if p == dir {
					found = true
					break
				}
			}
			if !found {
				_ = os.Setenv("PATH", dir+string(os.PathListSeparator)+cur)
			}
			return macDockerDesktopPath, nil
		}
	}
	return "", fmt.Errorf("docker не найден в PATH: установите Docker CLI; " +
		"на macOS добавьте /Applications/Docker.app/Contents/Resources/bin в PATH")
}

func runConnect(ctx context.Context, container string, env, command []string, in io.Reader, out, errOut io.Writer) error {
	dockerPath, err := findDockerCLI()
	if err != nil {
		return err
	}
	if err := checkDockerDaemon(ctx, dockerPath); err != nil {
		return err
	}
	if err := checkStandContainer(ctx, dockerPath, container); err != nil {
		return err
	}

	tty := stdinIsTerminal()
	workdir := connectWorkdir(container)
	fmt.Fprintf(out, "$ %s\n", displayConnectCommand(container, workdir, command))
	cmd := exec.CommandContext(ctx, dockerPath,
		connectArgs(container, tty, workdir, env, command)...)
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

// checkDockerDaemon отличает выключенный Docker от отсутствующего контейнера,
// чтобы не советовать пользователю `docker compose up`, когда демон не запущен.
func checkDockerDaemon(ctx context.Context, dockerPath string) error {
	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, dockerPath, "info", "--format", "{{.ServerVersion}}")
	raw, err := cmd.CombinedOutput()
	if err != nil {
		lower := strings.ToLower(string(raw))
		if strings.Contains(lower, "permission denied") {
			return fmt.Errorf("нет доступа к Docker-сокету: на Linux добавьте пользователя в группу docker или запустите docker через sudo")
		}
		return fmt.Errorf("Docker недоступен: %s, затем выполните `walrus start`: %w", docker.DockerStartHint(), err)
	}
	return nil
}

// checkStandContainer даёт понятную ошибку вместо "No such container", если
// стенд не поднят. Сам docker exec всё равно останется источником истины.
func checkStandContainer(ctx context.Context, dockerPath, container string) error {
	cmd := exec.CommandContext(ctx, dockerPath, "inspect", "--format", "{{.State.Running}}", container)
	raw, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("контейнер %s недоступен: выполните `walrus start` или пересоздайте стенд `walrus reset`", container)
	}
	if strings.TrimSpace(string(raw)) != "true" {
		return fmt.Errorf("контейнер %s остановлен: выполните `walrus start` или пересоздайте стенд `walrus reset`", container)
	}
	return nil
}

func stdinIsTerminal() bool {
	// os.ModeCharDevice мало: /dev/null тоже char-устройство, а docker exec -t
	// на нём падает с "the input device is not a TTY".
	return term.IsTerminal(int(os.Stdin.Fd()))
}
