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
