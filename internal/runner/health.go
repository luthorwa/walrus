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

// EtcdHealth - состояние etcd-кластера. Total фиксирован: в стенде три члена,
// даже если сейчас доступна только часть.
type EtcdHealth struct {
	Healthy int    `json:"healthy"`
	Total   int    `json:"total"`
	Leader  string `json:"leader,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Health - снимок состояния стенда для /api/cluster/health.
type Health struct {
	Healthy bool         `json:"healthy"`
	Nodes   []HealthNode `json:"nodes"`
	Etcd    EtcdHealth   `json:"etcd"`
	Error   string       `json:"error,omitempty"`
}

const (
	etcdMemberTotal  = 3
	etcdHealthCmdTMO = "1s"
)

// etcdEndpointStatus повторяет нужные поля `etcdctl endpoint status -w json`.
type etcdEndpointStatus struct {
	Endpoint string `json:"Endpoint"`
	Status   struct {
		Header struct {
			MemberID uint64 `json:"member_id"`
		} `json:"header"`
		Leader           uint64 `json:"leader"`
		RaftTerm         uint64 `json:"raftTerm"`
		RaftIndex        uint64 `json:"raftIndex"`
		RaftAppliedIndex uint64 `json:"raftAppliedIndex"`
	} `json:"Status"`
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

// execClient - минимальная часть docker.Client для опроса состояния стенда.
type execClient interface {
	Exec(ctx context.Context, containerName string, cmd []string) (stdout, stderr string, exitCode int, err error)
}

// ClusterHealth опрашивает Patroni через patronictl в контейнере - тем же
// способом, что и CI/e2e стенда. Docker-сокет уже нужен движку, поэтому
// отдельный HTTP-клиент к REST API не требуется.
func ClusterHealth(ctx context.Context, client *docker.Client) (Health, error) {
	if client == nil {
		return Health{}, fmt.Errorf("cluster health: docker client не задан")
	}
	return clusterHealth(ctx, client)
}

func clusterHealth(ctx context.Context, client execClient) (Health, error) {
	etcd := clusterEtcdHealth(ctx, client)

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
		health := healthFromMembers(members)
		health.Etcd = etcd
		return health, nil
	}

	if lastErr == nil {
		lastErr = fmt.Errorf("ни один узел кластера недоступен")
	}
	return Health{Etcd: etcd}, lastErr
}

// clusterEtcdHealth опрашивает все три etcd из dcs1. Ошибка etcd не должна
// ломать health Patroni: UI покажет, что доступно, а остальное пометит как 0/3.
func clusterEtcdHealth(ctx context.Context, client execClient) EtcdHealth {
	health := EtcdHealth{Total: etcdMemberTotal}
	stdout, _, code, err := client.Exec(ctx, "walrus-dcs1", []string{
		"etcdctl",
		"--endpoints=http://dcs1:2379,http://dcs2:2379,http://dcs3:2379",
		"--command-timeout=" + etcdHealthCmdTMO,
		"endpoint", "status", "--write-out=json",
	})
	if err != nil {
		health.Error = err.Error()
		return health
	}

	health = etcdHealthFromJSON([]byte(stdout))
	if code != 0 {
		// stderr etcdctl содержит многострочные JSON-предупреждения. В UI
		// нужна короткая причина, а не весь лог клиента.
		switch {
		case health.Healthy == 0:
			health.Error = "etcd недоступен"
		case health.Healthy < health.Total:
			health.Error = "часть членов etcd не отвечает"
		default:
			health.Error = "etcdctl завершился с ошибкой"
		}
	}
	return health
}

// etcdHealthFromJSON отделён от Docker, чтобы парсинг частичного ответа
// (один-два живых члена) проверялся юнит-тестами.
func etcdHealthFromJSON(raw []byte) EtcdHealth {
	out := EtcdHealth{Total: etcdMemberTotal}
	var members []etcdEndpointStatus
	if err := json.Unmarshal(raw, &members); err != nil {
		out.Error = fmt.Sprintf("разбор etcd endpoint status: %v", err)
		return out
	}
	out.Healthy = len(members)
	for _, m := range members {
		if m.Status.Leader != 0 && m.Status.Leader == m.Status.Header.MemberID {
			out.Leader = m.Endpoint
		}
	}
	if out.Healthy == 0 && out.Error == "" {
		out.Error = "etcd не вернул ни одного члена"
	}
	return out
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
