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
		{"свой origin", "http://127.0.0.1:8080", "127.0.0.1:8080", true},
		{"localhost", "http://localhost:8080", "localhost:8080", true},
		{"чужой хост", "http://evil.example", "127.0.0.1:8080", false},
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
