package runner

import "testing"

func TestHealthFromMembers_Healthy(t *testing.T) {
	lag := 0.0
	h := healthFromMembers([]patroniMember{
		{Member: "pg1", Host: "pg1", Role: "Replica", State: "streaming", LagMB: &lag},
		{Member: "pg2", Host: "pg2", Role: "Leader", State: "running"},
		{Member: "pg3", Host: "pg3", Role: "Replica", State: "streaming", LagMB: &lag},
	})
	if !h.Healthy {
		t.Fatalf("ожидался healthy, получено %+v", h)
	}
	if len(h.Nodes) != 3 {
		t.Fatalf("ожидалось 3 узла, получено %d", len(h.Nodes))
	}
}

func TestHealthFromMembers_Degraded(t *testing.T) {
	cases := map[string][]patroniMember{
		"два лидера": {
			{Role: "Leader", State: "running"},
			{Role: "Leader", State: "running"},
			{Role: "Replica", State: "streaming"},
		},
		"реплика не streaming": {
			{Role: "Leader", State: "running"},
			{Role: "Replica", State: "streaming"},
			{Role: "Replica", State: "stopped"},
		},
		"не хватает узла": {
			{Role: "Leader", State: "running"},
			{Role: "Replica", State: "streaming"},
		},
	}
	for name, members := range cases {
		t.Run(name, func(t *testing.T) {
			if h := healthFromMembers(members); h.Healthy {
				t.Fatalf("ожидался degraded, получено %+v", h)
			}
		})
	}
}

func TestEtcdHealthFromJSON_FullCluster(t *testing.T) {
	raw := []byte(`[
		{"Endpoint":"http://dcs1:2379","Status":{"header":{"member_id":1},"leader":3}},
		{"Endpoint":"http://dcs2:2379","Status":{"header":{"member_id":2},"leader":3}},
		{"Endpoint":"http://dcs3:2379","Status":{"header":{"member_id":3},"leader":3}}
	]`)
	h := etcdHealthFromJSON(raw)
	if h.Healthy != 3 || h.Total != 3 {
		t.Fatalf("health = %+v, ожидалось 3/3", h)
	}
	if h.Leader != "http://dcs3:2379" {
		t.Fatalf("leader = %q", h.Leader)
	}
	if h.Error != "" {
		t.Fatalf("неожиданная ошибка: %s", h.Error)
	}
}

func TestEtcdHealthFromJSON_PartialAndBroken(t *testing.T) {
	partial := etcdHealthFromJSON([]byte(`[
		{"Endpoint":"http://dcs1:2379","Status":{"header":{"member_id":1},"leader":1}}
	]`))
	if partial.Healthy != 1 || partial.Total != 3 || partial.Leader != "http://dcs1:2379" {
		t.Fatalf("partial = %+v", partial)
	}

	broken := etcdHealthFromJSON([]byte(`not json`))
	if broken.Healthy != 0 || broken.Total != 3 || broken.Error == "" {
		t.Fatalf("broken = %+v", broken)
	}

	empty := etcdHealthFromJSON([]byte(`[]`))
	if empty.Healthy != 0 || empty.Error == "" {
		t.Fatalf("empty = %+v", empty)
	}
}
