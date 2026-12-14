package stand

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/luthorwa/walrus/internal/runner"
	"github.com/luthorwa/walrus/internal/store"
)

const expectedStandContainers = 9

type ContainerStatus struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Health string `json:"health,omitempty"`
}

type SessionStatus struct {
	ScenarioID string `json:"scenario_id"`
	HintsUsed  int    `json:"hints_used"`
	StartedAt  string `json:"started_at,omitempty"`
}

// Status — снимок состояния Docker, стенда, кластера, веба и активной сессии.
// Status не возвращает ошибку при выключенном Docker: он описывает проблему
// в полях, чтобы её можно было напечатать и вернуть корректный код выхода.
type Status struct {
	Healthy          bool              `json:"healthy"`
	DockerAvailable  bool              `json:"docker_available"`
	DockerVersion    string            `json:"docker_version,omitempty"`
	DockerError      string            `json:"docker_error,omitempty"`
	ComposeAvailable bool              `json:"compose_available"`
	ComposeError     string            `json:"compose_error,omitempty"`
	ProjectDir       string            `json:"project_dir,omitempty"`
	ProjectError     string            `json:"project_error,omitempty"`
	Containers       []ContainerStatus `json:"containers"`
	ContainersError  string            `json:"containers_error,omitempty"`
	Health           *runner.Health    `json:"health,omitempty"`
	HealthError      string            `json:"health_error,omitempty"`
	WebURL           string            `json:"web_url"`
	WebAvailable     bool              `json:"web_available"`
	WebError         string            `json:"web_error,omitempty"`
	ActiveSession    *SessionStatus    `json:"active_session,omitempty"`
	SessionError     string            `json:"session_error,omitempty"`
}

// ExitCode: 0 — здоров, 1 — остановлен/деградирован, 2 — Docker недоступен.
func (s Status) ExitCode() int {
	if !s.DockerAvailable {
		return 2
	}
	if !s.Healthy {
		return 1
	}
	return 0
}

type composeContainer struct {
	Name     string `json:"Name"`
	Service  string `json:"Service"`
	State    string `json:"State"`
	Health   string `json:"Health"`
	ExitCode int    `json:"ExitCode"`
}

func parseComposePS(raw string) ([]ContainerStatus, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []ContainerStatus{}, nil
	}
	convert := func(items []composeContainer) []ContainerStatus {
		out := make([]ContainerStatus, 0, len(items))
		for _, it := range items {
			out = append(out, ContainerStatus{Name: it.Name, State: it.State, Health: it.Health})
		}
		return out
	}
	var arr []composeContainer
	if err := json.Unmarshal([]byte(trimmed), &arr); err == nil {
		return convert(arr), nil
	}
	// Старые версии compose печатают NDJSON: по объекту на строку.
	dec := json.NewDecoder(strings.NewReader(trimmed))
	var items []composeContainer
	for {
		var item composeContainer
		err := dec.Decode(&item)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return convert(items), nil
}

func containersHealthy(list []ContainerStatus) bool {
	if len(list) < expectedStandContainers {
		return false
	}
	for _, c := range list {
		if c.State != "running" {
			return false
		}
		if c.Health != "" && c.Health != "healthy" {
			return false
		}
	}
	return true
}

// Status собирает состояние всех подсистем стенда.
func (m *Manager) Status(ctx context.Context) (Status, error) {
	out := Status{
		WebURL:     m.webURL(),
		Containers: []ContainerStatus{},
	}

	if _, lerr := m.dockerCommand(); lerr != nil {
		out.DockerError = lerr.Error()
	} else {
		if version, verr := m.checkDocker(ctx); verr == nil {
			out.DockerAvailable = true
			out.DockerVersion = version
		} else {
			out.DockerError = verr.Error()
		}
	}

	if out.DockerAvailable {
		if err := m.checkCompose(ctx); err != nil {
			out.ComposeError = err.Error()
		} else {
			out.ComposeAvailable = true
			dir, err := m.EnsureProject()
			if err != nil {
				out.ProjectError = err.Error()
			} else {
				out.ProjectDir = dir
				stdout, stderr, err := m.composeCapture(ctx, dir, "ps", "--all", "--format", "json")
				if err != nil {
					out.ContainersError = fmt.Sprintf("docker compose ps: %v (%s)", err, strings.TrimSpace(stderr))
				} else if containers, perr := parseComposePS(stdout); perr != nil {
					out.ContainersError = fmt.Sprintf("разбор docker compose ps: %v", perr)
				} else {
					out.Containers = containers
				}
			}
		}

		if h, err := m.health(ctx); err != nil {
			out.HealthError = err.Error()
		} else {
			out.Health = &h
		}
	}

	if ok, err := m.checkWeb(ctx); err != nil {
		out.WebError = err.Error()
	} else if !ok {
		out.WebError = "HTTP не 200"
	} else {
		out.WebAvailable = true
	}

	st, err := store.Open(m.StateDB)
	if err != nil {
		out.SessionError = err.Error()
	} else {
		active, aerr := st.GetActiveSession()
		_ = st.Close()
		if aerr != nil {
			out.SessionError = aerr.Error()
		} else if active != nil {
			out.ActiveSession = &SessionStatus{
				ScenarioID: active.ScenarioID,
				HintsUsed:  active.HintsUsed,
				StartedAt:  active.StartedAt.Format(time.RFC3339),
			}
		}
	}

	out.Healthy = out.DockerAvailable && out.ComposeAvailable &&
		out.ProjectError == "" && out.ContainersError == "" &&
		containersHealthy(out.Containers) &&
		out.Health != nil && healthReady(*out.Health) &&
		out.WebAvailable
	return out, nil
}

// FormatStatus печатает человекочитаемую сводку для `walrus status`.
func FormatStatus(s Status) string {
	var b strings.Builder
	if s.DockerAvailable {
		if s.DockerVersion != "" {
			fmt.Fprintf(&b, "Docker: запущен (%s)\n", s.DockerVersion)
		} else {
			fmt.Fprintln(&b, "Docker: запущен")
		}
	} else {
		fmt.Fprintf(&b, "Docker: недоступен — %s\n", s.DockerError)
	}

	if s.DockerAvailable {
		switch {
		case !s.ComposeAvailable:
			fmt.Fprintf(&b, "Стенд: docker compose недоступен — %s\n", s.ComposeError)
		case s.ProjectError != "":
			fmt.Fprintf(&b, "Стенд: %s\n", s.ProjectError)
		case s.ContainersError != "":
			fmt.Fprintf(&b, "Стенд: %s\n", s.ContainersError)
		default:
			running, healthy := 0, 0
			for _, c := range s.Containers {
				if c.State == "running" {
					running++
				}
				if c.State == "running" && (c.Health == "" || c.Health == "healthy") {
					healthy++
				}
			}
			fmt.Fprintf(&b, "Стенд: %d/%d контейнеров запущено, %d healthy\n",
				running, expectedStandContainers, healthy)
		}

		if s.Health != nil {
			leaders, replicas := 0, 0
			for _, n := range s.Health.Nodes {
				switch n.Role {
				case "Leader":
					leaders++
				case "Replica":
					replicas++
				}
			}
			fmt.Fprintf(&b, "Patroni: %d узлов (%d leader, %d replica), %s\n",
				len(s.Health.Nodes), leaders, replicas, healthWord(s.Health.Healthy))
			fmt.Fprintf(&b, "etcd: %d/%d%s\n",
				s.Health.Etcd.Healthy, s.Health.Etcd.Total, leaderSuffix(s.Health.Etcd.Leader))
		} else if s.HealthError != "" {
			fmt.Fprintf(&b, "Кластер: %s\n", s.HealthError)
		}
	}

	if s.WebAvailable {
		fmt.Fprintf(&b, "Веб-интерфейс: доступен (%s)\n", s.WebURL)
	} else if s.WebError != "" {
		fmt.Fprintf(&b, "Веб-интерфейс: недоступен (%s)\n", s.WebError)
	} else {
		fmt.Fprintf(&b, "Веб-интерфейс: недоступен (%s)\n", s.WebURL)
	}

	switch {
	case s.SessionError != "":
		fmt.Fprintf(&b, "Активная сессия: ошибка чтения — %s\n", s.SessionError)
	case s.ActiveSession != nil:
		fmt.Fprintf(&b, "Активная сессия: %s (подсказок: %d, начата %s)\n",
			s.ActiveSession.ScenarioID, s.ActiveSession.HintsUsed, s.ActiveSession.StartedAt)
	default:
		fmt.Fprintln(&b, "Активная сессия: нет")
	}

	if s.Healthy {
		fmt.Fprintln(&b, "Итог: стенд здоров")
	} else if !s.DockerAvailable {
		fmt.Fprintln(&b, "Итог: Docker недоступен")
	} else {
		fmt.Fprintln(&b, "Итог: стенд остановлен или деградирован")
	}
	return b.String()
}

func healthWord(ok bool) string {
	if ok {
		return "healthy"
	}
	return "degraded"
}

func leaderSuffix(leader string) string {
	if leader == "" {
		return ""
	}
	return ", лидер " + leader
}
