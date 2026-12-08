package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/luthorwa/walrus/internal/docker"
)

// HealthNode - состояние одного члена Patroni-кластера.
type HealthNode struct {
	Name  string   `json:"name"`
	Host  string   `json:"host,omitempty"`
	Role  string   `json:"role"`
	State string   `json:"state"`
	LagMB *float64 `json:"lag_mb,omitempty"`
}

// Health - снимок состояния стенда для /api/cluster/health.
type Health struct {
	Healthy bool         `json:"healthy"`
	Nodes   []HealthNode `json:"nodes"`
	Error   string       `json:"error,omitempty"`
}

// patroniMember повторяет JSON-поля `patronictl list -f json`.
type patroniMember struct {
	Cluster string   `json:"Cluster"`
	Member  string   `json:"Member"`
	Host    string   `json:"Host"`
	Role    string   `json:"Role"`
	State   string   `json:"State"`
	LagMB   *float64 `json:"Lag in MB"`
}

// ClusterHealth опрашивает Patroni через patronictl в контейнере - тем же
// способом, что и CI/e2e стенда. Docker-сокет уже нужен движку, поэтому
// отдельный HTTP-клиент к REST API не требуется.
func ClusterHealth(ctx context.Context, client *docker.Client) (Health, error) {
	if client == nil {
		return Health{}, fmt.Errorf("cluster health: docker client не задан")
	}

	var lastErr error
	for _, container := range []string{"walrus-pg1", "walrus-pg2", "walrus-pg3"} {
		stdout, stderr, code, err := client.Exec(ctx, container,
			[]string{"patronictl", "list", "-f", "json"})
		if err != nil {
			lastErr = err
			continue
		}
		if code != 0 {
			lastErr = fmt.Errorf("patronictl в %s завершился с кодом %d: %s",
				container, code, strings.TrimSpace(stderr))
			continue
		}

		var members []patroniMember
		if err := json.Unmarshal([]byte(stdout), &members); err != nil {
			lastErr = fmt.Errorf("разбор patronictl list -f json: %w", err)
			continue
		}
		return healthFromMembers(members), nil
	}

	if lastErr == nil {
		lastErr = fmt.Errorf("ни один узел кластера недоступен")
	}
	return Health{}, lastErr
}

func healthFromMembers(members []patroniMember) Health {
	out := Health{
		Healthy: len(members) == 3,
		Nodes:   make([]HealthNode, 0, len(members)),
	}
	leaders, replicas := 0, 0
	for _, m := range members {
		node := HealthNode{
			Name:  m.Member,
			Host:  m.Host,
			Role:  m.Role,
			State: m.State,
			LagMB: m.LagMB,
		}
		out.Nodes = append(out.Nodes, node)

		switch m.Role {
		case "Leader":
			leaders++
			if m.State != "running" {
				out.Healthy = false
			}
		case "Replica":
			replicas++
			if m.State != "streaming" {
				out.Healthy = false
			}
		}
	}
	if leaders != 1 || replicas != 2 {
		out.Healthy = false
	}
	return out
}
