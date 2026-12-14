package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/luthorwa/walrus/internal/docker"
	"github.com/luthorwa/walrus/internal/engine"
	"github.com/luthorwa/walrus/internal/scenario"
)

// Типы шагов и детекторов заданы локальными константами, чтобы пакет не
// зависел от наличия одноимённых констант в пакете scenario.
const (
	stepTypeShell   = "shell"
	stepTypeSQL     = "sql"
	detectTypeSQL   = "sql"
	detectTypeShell = "shell"
)

// dockerClient - минимальная часть docker.Client, которая нужна адаптеру.
// Интерфейс позволяет юнит-тестам подменить стенд без запуска Docker.
type dockerClient interface {
	Exec(ctx context.Context, containerName string, cmd []string) (stdout, stderr string, exitCode int, err error)
	QueryValue(ctx context.Context, dsn string, query string, args ...any) (any, error)
}

// dockerAdapter реализует три интерфейса engine поверх internal/docker:
// они делят одну зависимость (docker.Client) и одну карту узлов.
type dockerAdapter struct {
	client dockerClient
	nodes  map[string]int
	dbHost string
	log    engine.Logger
}

var (
	_ engine.Executor         = (*dockerAdapter)(nil)
	_ engine.Checker          = (*dockerAdapter)(nil)
	_ engine.TopologyResolver = (*dockerAdapter)(nil)
)

func newDockerAdapter(c *docker.Client, nodes map[string]int, dbHost string, log engine.Logger) *dockerAdapter {
	return newDockerAdapterWithClient(c, nodes, dbHost, log)
}

func newDockerAdapterWithClient(c dockerClient, nodes map[string]int, dbHost string, log engine.Logger) *dockerAdapter {
	return &dockerAdapter{client: c, nodes: nodes, dbHost: dbHost, log: log}
}

// RunStep выполняет шаг сценария. Target уже резолвлен движком в имя контейнера.
func (a *dockerAdapter) RunStep(ctx context.Context, step scenario.Step) error {
	switch step.Type {
	case stepTypeShell:
		_, stderr, code, err := a.client.Exec(ctx, step.Target, []string{"sh", "-c", step.Cmd})
		if err != nil {
			return fmt.Errorf("шаг shell на %s: %w", step.Target, err)
		}
		if code != 0 {
			return fmt.Errorf("шаг shell на %s завершился с кодом %d: %s",
				step.Target, code, strings.TrimSpace(stderr))
		}
		return nil

	case stepTypeSQL:
		dsn, err := dsnFor(a.dbHost, a.nodes, step.Target)
		if err != nil {
			return err
		}
		// Шаг-sql - побочный эффект (ALTER SYSTEM, terminate_backend).
		// Пустой результат здесь не ошибка: QueryValue вернёт docker.ErrNoRows.
		if _, err := a.client.QueryValue(ctx, dsn, step.Query); err != nil &&
			!errors.Is(err, docker.ErrNoRows) {
			return fmt.Errorf("шаг sql на %s: %w", step.Target, err)
		}
		return nil
	}
	return fmt.Errorf("%w: неизвестный тип шага %q", ErrInvalidScenario, step.Type)
}

// Check возвращает фактическое значение детектора строкой.
func (a *dockerAdapter) Check(ctx context.Context, d scenario.Detect) (string, error) {
	switch d.Type {
	case detectTypeSQL:
		dsn, err := dsnFor(a.dbHost, a.nodes, d.Target)
		if err != nil {
			return "", err
		}
		val, err := a.client.QueryValue(ctx, dsn, d.Query)
		if err != nil {
			// Здесь ErrNoRows - ошибка: сравнивать не с чем.
			return "", fmt.Errorf("детектор sql на %s: %w", d.Target, err)
		}
		return fmt.Sprintf("%v", val), nil

	case detectTypeShell:
		stdout, stderr, code, err := a.client.Exec(ctx, d.Target, []string{"sh", "-c", d.Cmd})
		if err != nil {
			return "", fmt.Errorf("детектор shell на %s: %w", d.Target, err)
		}
		if code != 0 {
			return "", fmt.Errorf("детектор shell на %s завершился с кодом %d: %s",
				d.Target, code, strings.TrimSpace(stderr))
		}
		return strings.TrimSpace(stdout), nil
	}
	return "", fmt.Errorf("%w: неизвестный тип детектора %q", ErrInvalidScenario, d.Type)
}

// Resolve переводит роль в имя контейнера на текущий момент.
func (a *dockerAdapter) Resolve(ctx context.Context, target string) (string, error) {
	// PgBouncer - не член Patroni-кластера: его имя известно заранее, а
	// pg_is_in_recovery() через пул вернул бы состояние primary и испортил
	// разрешение ролей primary/replica.
	if target == roleNamePgbouncer {
		return pgbouncerContainerName, nil
	}
	if !isRoleTarget(target) {
		// Имя контейнера передано явно - проверяем только, что оно известно.
		if _, err := nodePort(a.nodes, target); err != nil {
			return "", err
		}
		return target, nil
	}

	var primary, replica string
	for _, name := range nodeNames(a.nodes) {
		dsn, err := dsnFor(a.dbHost, a.nodes, name)
		if err != nil {
			continue
		}
		val, err := a.client.QueryValue(ctx, dsn, "SELECT pg_is_in_recovery()")
		if err != nil {
			// Узел недоступен - это нормально для упавшего стенда, идём дальше.
			if a.log != nil {
				a.log.Debugf("resolve: узел %s недоступен: %v", name, err)
			}
			continue
		}
		if asBool(val) {
			if replica == "" {
				replica = name
			}
		} else if primary == "" {
			primary = name
		}
		if primary != "" && replica != "" {
			break
		}
	}

	switch target {
	case roleNamePrimary:
		if primary == "" {
			return "", contextf(ErrNodeNotFound, "не найден primary среди узлов (%s)",
				strings.Join(nodeNames(a.nodes), ", "))
		}
		return primary, nil
	default:
		if replica == "" {
			return "", contextf(ErrNodeNotFound, "не найдена реплика среди узлов (%s)",
				strings.Join(nodeNames(a.nodes), ", "))
		}
		return replica, nil
	}
}

// asBool приводит результат QueryValue к bool (pgx отдаёт bool, но
// промежуточные обёртки могут дать строку).
func asBool(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return strings.EqualFold(t, "true") || t == "t" || t == "1"
	default:
		return strings.EqualFold(fmt.Sprintf("%v", v), "true")
	}
}
