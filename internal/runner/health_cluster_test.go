package runner

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type fakeExecClient struct {
	fn func(ctx context.Context, container string, cmd []string) (string, string, int, error)
}

func (f *fakeExecClient) Exec(ctx context.Context, container string, cmd []string) (string, string, int, error) {
	return f.fn(ctx, container, cmd)
}

const healthyMembersJSON = `[
  {"Member":"pg1","Host":"pg1","Role":"Leader","State":"running"},
  {"Member":"pg2","Host":"pg2","Role":"Replica","State":"streaming"},
  {"Member":"pg3","Host":"pg3","Role":"Replica","State":"streaming"}
]`

const healthyEtcdJSON = `[
  {"Endpoint":"http://dcs1:2379","Status":{"header":{"member_id":1},"leader":2}},
  {"Endpoint":"http://dcs2:2379","Status":{"header":{"member_id":2},"leader":2}},
  {"Endpoint":"http://dcs3:2379","Status":{"header":{"member_id":3},"leader":2}}
]`

func TestClusterHealth_NilClient(t *testing.T) {
	if _, err := ClusterHealth(context.Background(), nil); err == nil {
		t.Fatal("ClusterHealth(nil) должен возвращать ошибку")
	}
}

func TestClusterHealth_SuccessAndFallbackContainer(t *testing.T) {
	var pgCalls int
	client := &fakeExecClient{fn: func(_ context.Context, container string, cmd []string) (string, string, int, error) {
		if container == "walrus-dcs1" {
			return healthyEtcdJSON, "", 0, nil
		}
		if len(cmd) > 0 && cmd[0] == "patronictl" {
			pgCalls++
			if container == "walrus-pg1" {
				return "", "not ready", 1, nil // первый узел не ответил
			}
			return healthyMembersJSON, "", 0, nil
		}
		return "", "unexpected", 1, nil
	}}

	health, err := clusterHealth(context.Background(), client)
	if err != nil {
		t.Fatalf("clusterHealth: %v", err)
	}
	if !health.Healthy {
		t.Fatalf("ожидался healthy: %+v", health)
	}
	if len(health.Nodes) != 3 || health.Nodes[0].Name != "pg1" {
		t.Fatalf("nodes = %+v", health.Nodes)
	}
	if health.Etcd.Healthy != 3 || health.Etcd.Leader != "http://dcs2:2379" {
		t.Fatalf("etcd = %+v", health.Etcd)
	}
	if pgCalls != 2 {
		t.Fatalf("patronictl вызван %d раз, ожидалось 2 (pg1 упал, pg2 ответил)", pgCalls)
	}
}

func TestClusterHealth_AllPatroniContainersFail(t *testing.T) {
	cases := map[string]func(container string) (string, string, int, error){
		"exec error": func(string) (string, string, int, error) {
			return "", "", -1, errors.New("container unavailable")
		},
		"non-zero exit": func(string) (string, string, int, error) {
			return "", "patroni down", 1, nil
		},
		"invalid json": func(string) (string, string, int, error) {
			return "not json", "", 0, nil
		},
	}
	for name, pgFn := range cases {
		t.Run(name, func(t *testing.T) {
			client := &fakeExecClient{fn: func(_ context.Context, container string, _ []string) (string, string, int, error) {
				if container == "walrus-dcs1" {
					return healthyEtcdJSON, "", 0, nil
				}
				return pgFn(container)
			}}
			health, err := clusterHealth(context.Background(), client)
			if err == nil {
				t.Fatalf("ожидалась ошибка, health=%+v", health)
			}
			if health.Healthy {
				t.Fatalf("health не может быть healthy: %+v", health)
			}
			if health.Etcd.Healthy != 3 {
				t.Fatalf("etcd-часть должна сохраниться при ошибке Patroni: %+v", health.Etcd)
			}
		})
	}
}

func TestClusterEtcdHealth_ErrorsAndCodes(t *testing.T) {
	t.Run("exec error", func(t *testing.T) {
		client := &fakeExecClient{fn: func(context.Context, string, []string) (string, string, int, error) {
			return "", "", -1, errors.New("docker down")
		}}
		h := clusterEtcdHealth(context.Background(), client)
		if h.Healthy != 0 || h.Total != 3 || !strings.Contains(h.Error, "docker down") {
			t.Fatalf("etcd health = %+v", h)
		}
	})

	cases := []struct {
		name string
		out  string
		want string
	}{
		{"healthy 0", "[]", "etcd недоступен"},
		{"partial", `[{"Endpoint":"http://dcs1:2379","Status":{"header":{"member_id":1},"leader":1}}]`, "часть членов etcd не отвечает"},
		{"all 3 with error code", healthyEtcdJSON, "etcdctl завершился с ошибкой"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakeExecClient{fn: func(context.Context, string, []string) (string, string, int, error) {
				return tc.out, "warning", 1, nil
			}}
			h := clusterEtcdHealth(context.Background(), client)
			if h.Error != tc.want {
				t.Fatalf("Error = %q, ожидалось %q (health=%+v)", h.Error, tc.want, h)
			}
		})
	}

	t.Run("invalid JSON при нулевом коде", func(t *testing.T) {
		client := &fakeExecClient{fn: func(context.Context, string, []string) (string, string, int, error) {
			return "not json", "", 0, nil
		}}
		h := clusterEtcdHealth(context.Background(), client)
		if h.Healthy != 0 || !strings.Contains(h.Error, "разбор etcd") {
			t.Fatalf("etcd health = %+v", h)
		}
	})
}
