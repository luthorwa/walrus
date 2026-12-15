package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
)

func TestSameOrigin(t *testing.T) {
	cases := []struct {
		name   string
		origin string
		host   string
		want   bool
	}{
		{"без Origin (CLI, тесты)", "", "127.0.0.1:8080", true},
		{"без Origin, но чужой Host", "", "evil.example:8080", false},
		{"свой origin", "http://127.0.0.1:8080", "127.0.0.1:8080", true},
		{"localhost", "http://localhost:8080", "localhost:8080", true},
		{"IPv6 loopback", "http://[::1]:8080", "[::1]:8080", true},
		{"чужой хост", "http://evil.example", "127.0.0.1:8080", false},
		{"DNS rebinding", "http://evil.example:8080", "evil.example:8080", false},
		{"другой порт", "http://127.0.0.1:9999", "127.0.0.1:8080", false},
		{"мусор", "://bad", "127.0.0.1:8080", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/api/term/ws", nil)
			r.Host = tc.host
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			if got := sameOrigin(r); got != tc.want {
				t.Fatalf("sameOrigin() = %v, ожидалось %v", got, tc.want)
			}
		})
	}
}

func TestSameOriginRequestRejectsCrossSite(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/api/run/cancel", nil)
	r.Host = "127.0.0.1:8080"
	r.Header.Set("Origin", "http://evil.example")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	if sameOriginRequest(r) {
		t.Fatal("межсайтовый POST не должен проходить")
	}

	r.Header.Set("Origin", "http://127.0.0.1:8080")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if !sameOriginRequest(r) {
		t.Fatal("свой POST должен проходить")
	}
}

func TestWebSocketRejectsCrossOrigin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
	}))
	defer srv.Close()

	u := "ws" + strings.TrimPrefix(srv.URL, "http")
	_, resp, err := websocket.DefaultDialer.Dial(u, http.Header{"Origin": []string{"http://evil.example"}})
	if err == nil {
		t.Fatal("ожидался отказ для чужого Origin")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("ожидался 403, получено %d (err=%v)", status, err)
	}
}

func TestWebSocketAcceptsSameOrigin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
	}))
	defer srv.Close()

	u := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(u, http.Header{"Origin": []string{srv.URL}})
	if err != nil {
		t.Fatalf("свой Origin должен проходить: %v", err)
	}
	_ = conn.Close()
}

func TestLoopbackHost(t *testing.T) {
	cases := map[string]bool{
		"127.0.0.1:8080": true,
		"127.0.0.1":      true,
		"localhost:8080": true,
		"LOCALHOST:8080": true,
		"[::1]:8080":     true,
		"::1":            true,
		"192.168.1.5":    false,
		"evil.example":   false,
		"":               false,
	}
	for host, want := range cases {
		if got := loopbackHost(host); got != want {
			t.Errorf("loopbackHost(%q) = %v, ожидалось %v", host, got, want)
		}
	}
}

func TestSecurityHeaders(t *testing.T) {
	s := newServer(config{StaticDir: t.TempDir()}, nil, nil)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/run/status", nil))
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q", got)
	}
	if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("X-Frame-Options = %q", got)
	}
	if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("Referrer-Policy = %q", got)
	}
}
