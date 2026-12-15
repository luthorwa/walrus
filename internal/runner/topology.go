package runner

import (
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/luthorwa/walrus/internal/scenario"
)

// DefaultNodes - лабораторный стенд: имя контейнера -> хостовый порт.
//
// Порты соответствуют пробросу из compose (5432/5433/5434), креды -
// laboratory из group_vars/all.yml. HAProxy (5000/5001) сознательно не
// используется: детектор обязан смотреть на конкретный узел, а не на текущего
// лидера за балансировщиком.
var DefaultNodes = map[string]int{
	"walrus-pg1": 5432,
	"walrus-pg2": 5433,
	"walrus-pg3": 5434,
}

// auxNodes - не-PostgreSQL узлы стенда. Они НЕ входят в DefaultNodes:
// Resolve(primary/replica) перебирает DefaultNodes и опрашивает
// pg_is_in_recovery(); pgbouncer проксирует на primary и мог бы быть ошибочно
// принят за него. Отдельная карта сохраняет разрешение ролей неизменным.
// DCS-узлы добавлены для shell-шагов сценариев (etcdctl, ps, pkill): их
// явные имена контейнеров тоже должны проходить проверку nodePort.
var auxNodes = map[string]int{
	pgbouncerContainerName: pgbouncerHostPort,
	"walrus-dcs1":          2379,
	"walrus-dcs2":          12379,
	"walrus-dcs3":          22379,
	"walrus-haproxy":       5000,
}

const (
	defaultDBUser     = "postgres"
	defaultDBPassword = "walrus"
	defaultDBName     = "postgres"
	defaultDBHost     = "localhost"
	defaultConnectSec = 5

	roleNamePrimary   = "primary"
	roleNameReplica   = "replica"
	roleNamePgbouncer = "pgbouncer"

	// Псевдо-узел PgBouncer: SQL-шаги идут на localhost:6432, shell-шаги -
	// в контейнер walrus-pgbouncer. Прямые цели primary/replica и явные имена
	// контейнеров по-прежнему работают через DefaultNodes.
	pgbouncerContainerName = "walrus-pgbouncer"
	pgbouncerHostPort      = 6432

	// fallbackRecheckTimeout - страховка для сценария без detect.
	fallbackRecheckTimeout = 30 * time.Second
	// recheckPollFactor: сколько тиков поллинга должен покрыть Recheck,
	// если у detect не задан Timeout (0 = "без предела" по контракту engine).
	recheckPollFactor = 5
	// recheckCeiling - жёсткий потолок ожидания после команды "done".
	// Интерактивный цикл не должен превращаться в трёхминутный неподвижный
	// прогресс-бар: transaction-id-wraparound-risk имеет detect.timeout 120s.
	// Побочный эффект принят осознанно: Recheck может честно ответить "ещё не
	// исправлено" раньше, чем симптом реально ушёл; пользователь вызовет done
	// повторно. Это лучше, чем 120 секунд без обратной связи.
	recheckCeiling = 60 * time.Second
)

// ParseNodeOverrides применяет флаги --node name=port поверх DefaultNodes.
func ParseNodeOverrides(specs []string) (map[string]int, error) {
	return parseNodeOverrides(specs)
}

// nodeNames возвращает имена узлов в стабильном порядке.
func nodeNames(nodes map[string]int) []string {
	out := make([]string, 0, len(nodes))
	for name := range nodes {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// parseNodeOverrides применяет флаги --node name=port поверх DefaultNodes.
func parseNodeOverrides(specs []string) (map[string]int, error) {
	nodes := make(map[string]int, len(DefaultNodes)+len(specs))
	for name, port := range DefaultNodes {
		nodes[name] = port
	}
	for _, spec := range specs {
		idx := strings.LastIndex(spec, "=")
		if idx <= 0 || idx == len(spec)-1 {
			return nil, contextf(ErrNodeNotFound, "ожидалось имя=порт, получено %q", spec)
		}
		name := strings.TrimSpace(spec[:idx])
		port, err := strconv.Atoi(strings.TrimSpace(spec[idx+1:]))
		if err != nil || port <= 0 || port > 65535 {
			return nil, contextf(ErrNodeNotFound, "некорректный порт в %q", spec)
		}
		nodes[name] = port
	}
	return nodes, nil
}

// nodePort возвращает хостовый порт для контейнера.
func nodePort(nodes map[string]int, containerName string) (int, error) {
	if port, ok := auxNodes[containerName]; ok {
		return port, nil
	}
	port, ok := nodes[containerName]
	if !ok {
		return 0, contextf(ErrNodeNotFound, "контейнер %q не описан в карте узлов (известны: %s)",
			containerName, strings.Join(nodeNames(nodes), ", "))
	}
	return port, nil
}

// dsnFor строит DSN к узлу. host задаёт адрес, на котором доступны порты:
// CLI работает на хосте (localhost), сервис в контейнере поднимает те же
// номера через WALRUS_WEB_FORWARD, поэтому тоже использует localhost.
func dsnFor(host string, nodes map[string]int, containerName string) (string, error) {
	port, err := nodePort(nodes, containerName)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(host) == "" {
		host = defaultDBHost
	}
	u := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(defaultDBUser, defaultDBPassword),
		Host:   net.JoinHostPort(host, strconv.Itoa(port)),
		Path:   "/" + defaultDBName,
	}
	q := u.Query()
	q.Set("sslmode", "disable")
	q.Set("connect_timeout", strconv.Itoa(defaultConnectSec))
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// recheckTimeout выводит таймаут "проверки перед solved" из характеристик
// сценария: max(detect.Timeout, detect.PollInterval*5) по всем detect, но не
// больше recheckCeiling. Timeout == 0 по контракту engine означает "без
// предела", поэтому в этом случае таймаут задаёт PollInterval*5; если и его
// нет - fallbackRecheckTimeout.
func recheckTimeout(sc *scenario.Scenario) time.Duration {
	if sc == nil {
		return fallbackRecheckTimeout
	}
	var out time.Duration
	for _, d := range sc.Detect {
		candidate := d.PollInterval * recheckPollFactor
		if d.Timeout > candidate {
			candidate = d.Timeout
		}
		if candidate > out {
			out = candidate
		}
	}
	switch {
	case out <= 0:
		return fallbackRecheckTimeout
	case out > recheckCeiling:
		return recheckCeiling
	default:
		return out
	}
}

// isRoleTarget сообщает, является ли target ролью, а не именем контейнера.
func isRoleTarget(target string) bool {
	return target == roleNamePrimary || target == roleNameReplica || target == roleNamePgbouncer
}
