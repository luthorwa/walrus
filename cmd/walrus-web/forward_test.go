package main

import (
	"io"
	"net"
	"testing"
	"time"
)

// echoServer отвечает тем же, что получил: так проверяется сквозной проброс
// без реального PostgreSQL.
func echoServer(t *testing.T) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(c)
		}
	}()
	return ln.Addr().String(), func() { _ = ln.Close() }
}

func TestParseForwards(t *testing.T) {
	t.Run("пусто", func(t *testing.T) {
		specs, err := parseForwards("  ")
		if err != nil || specs != nil {
			t.Fatalf("parseForwards = %v, %v", specs, err)
		}
	})

	t.Run("список", func(t *testing.T) {
		specs, err := parseForwards("127.0.0.1:5432=pg1:5432, 127.0.0.1:6432=pgbouncer:6432 ")
		if err != nil {
			t.Fatalf("parseForwards: %v", err)
		}
		if len(specs) != 2 || specs[1].Target != "pgbouncer:6432" {
			t.Fatalf("specs = %+v", specs)
		}
	})

	for name, raw := range map[string]string{
		"без разделителя": "127.0.0.1:5432",
		"пустой listen":   "=pg1:5432",
		"пустой target":   "127.0.0.1:5432=",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseForwards(raw); err == nil {
				t.Fatalf("ожидалась ошибка для %q", raw)
			}
		})
	}
}

func TestForwarderProxies(t *testing.T) {
	target, stop := echoServer(t)
	defer stop()

	f := newForwarder([]forwardSpec{{Listen: "127.0.0.1:0", Target: target}})
	if err := f.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer f.Close()

	addr := f.ListenAddrs()[0]
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(buf) != "ping" {
		t.Fatalf("получено %q", buf)
	}
}

func TestForwarderCloseStopsListeners(t *testing.T) {
	target, stop := echoServer(t)
	defer stop()

	f := newForwarder([]forwardSpec{{Listen: "127.0.0.1:0", Target: target}})
	if err := f.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	addr := f.ListenAddrs()[0]
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		t.Fatalf("порт %s всё ещё принимает соединения", addr)
	}
	// Повторный Close безопасен: defer в run() может вызвать его дважды.
	if err := f.Close(); err != nil {
		t.Fatalf("повторный Close: %v", err)
	}
}

func TestForwarderTargetDown(t *testing.T) {
	// Свободный порт: слушатель сразу закрыт, цель недоступна.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	deadAddr := ln.Addr().String()
	_ = ln.Close()

	f := newForwarder([]forwardSpec{{Listen: "127.0.0.1:0", Target: deadAddr}})
	if err := f.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer f.Close()

	conn, err := net.Dial("tcp", f.ListenAddrs()[0])
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 1)
	if _, err := conn.Read(buf); err == nil {
		t.Fatal("ожидалось закрытие соединения при недоступной цели")
	}
}

func TestForwarderStartFailsOnBusyPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	f := newForwarder([]forwardSpec{{Listen: ln.Addr().String(), Target: "127.0.0.1:1"}})
	if err := f.Start(); err == nil {
		_ = f.Close()
		t.Fatal("ожидалась ошибка: порт уже занят")
	}
}
