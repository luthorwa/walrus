package main

import (
	"fmt"
	"io"
	"log"
	"net"
	"strings"
	"sync"
	"time"
)

// forwardDialTimeout ограничивает подключение к цели: иначе клиент внутри
// контейнера висел бы на недоступном сервисе до своего connect_timeout.
const forwardDialTimeout = 5 * time.Second

// forwardSpec - один TCP-проброс: локальный адрес и адрес цели.
type forwardSpec struct {
	Listen string
	Target string
}

// parseForwards разбирает список "listen=target" через запятую.
//
// Зачем это нужно: наружу опубликованы только loopback-порты хоста, чтобы
// стенд не был доступен из локальной сети. Веб-сервис живёт в контейнере, где
// таких портов нет, поэтому он поднимает пробросы 127.0.0.1:5432..5434 →
// pg1/pg2/pg3 и т.п. и работает с обычным WALRUS_DB_HOST=localhost. Так и
// CLI на хосте, и код в контейнере видят одну и ту же карту портов, а наружу
// ничего не открывается.
func parseForwards(raw string) ([]forwardSpec, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	specs := make([]forwardSpec, 0, 4)
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		listen, target, ok := strings.Cut(item, "=")
		if !ok {
			return nil, fmt.Errorf("проброс %q: ожидалось listen=target", item)
		}
		specs = append(specs, forwardSpec{
			Listen: strings.TrimSpace(listen),
			Target: strings.TrimSpace(target),
		})
	}
	for _, s := range specs {
		if s.Listen == "" || s.Target == "" {
			return nil, fmt.Errorf("проброс %q=%q: пустой адрес", s.Listen, s.Target)
		}
	}
	return specs, nil
}

// forwarder держит набор TCP-пробросов. Соединения обслуживаются отдельными
// горутинами, поэтому медленный клиент не блокирует остальные, а Close
// закрывает и слушателей, и активные соединения (иначе io.Copy висел бы до
// конца процесса).
type forwarder struct {
	specs []forwardSpec

	mu        sync.Mutex
	listeners []net.Listener
	conns     map[net.Conn]struct{}
	closed    bool
}

func newForwarder(specs []forwardSpec) *forwarder {
	return &forwarder{specs: specs, conns: make(map[net.Conn]struct{})}
}

// Start поднимает все слушатели. При ошибке уже открытые закрываются: сервис
// без части пробросов работал бы, но часть сценариев молча ломалась бы.
func (f *forwarder) Start() error {
	for _, s := range f.specs {
		ln, err := net.Listen("tcp", s.Listen)
		if err != nil {
			_ = f.Close()
			return fmt.Errorf("проброс %s: %w", s.Listen, err)
		}
		f.mu.Lock()
		f.listeners = append(f.listeners, ln)
		f.mu.Unlock()
		log.Printf("walrus-web: проброс %s -> %s", ln.Addr(), s.Target)
		go f.acceptLoop(ln, s.Target)
	}
	return nil
}

// ListenAddrs возвращает фактические адреса слушателей (важно при ":0").
func (f *forwarder) ListenAddrs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.listeners))
	for _, ln := range f.listeners {
		out = append(out, ln.Addr().String())
	}
	return out
}

func (f *forwarder) acceptLoop(ln net.Listener, target string) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go f.serve(conn, target)
	}
}

func (f *forwarder) serve(client net.Conn, target string) {
	if !f.track(client) {
		_ = client.Close()
		return
	}
	dialer := net.Dialer{Timeout: forwardDialTimeout}
	upstream, err := dialer.Dial("tcp", target)
	if err != nil {
		_ = client.Close()
		f.untrack(client)
		return
	}
	if !f.track(upstream) {
		_ = client.Close()
		_ = upstream.Close()
		return
	}
	pipeConns(client, upstream)
	_ = client.Close()
	_ = upstream.Close()
	f.untrack(client)
	f.untrack(upstream)
}

// track регистрирует соединение; false, если проброс уже остановлен.
func (f *forwarder) track(c net.Conn) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return false
	}
	f.conns[c] = struct{}{}
	return true
}

func (f *forwarder) untrack(c net.Conn) {
	f.mu.Lock()
	delete(f.conns, c)
	f.mu.Unlock()
}

// Close останавливает пробросы: слушатели и активные соединения.
func (f *forwarder) Close() error {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return nil
	}
	f.closed = true
	listeners := f.listeners
	f.listeners = nil
	conns := make([]net.Conn, 0, len(f.conns))
	for c := range f.conns {
		conns = append(conns, c)
	}
	f.mu.Unlock()

	for _, ln := range listeners {
		_ = ln.Close()
	}
	for _, c := range conns {
		_ = c.Close()
	}
	return nil
}

// pipeConns копирует данные в обе стороны. CloseWrite после EOF нужен, чтобы
// psql с \q и pg_dump завершали соединение сразу, а не по таймауту: иначе
// сервер ждал бы закрытия, пока клиент уже ушёл.
func pipeConns(a, b net.Conn) {
	var wg sync.WaitGroup
	copyOne := func(dst, src net.Conn) {
		defer wg.Done()
		_, _ = io.Copy(dst, src)
		if tc, ok := dst.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}
	wg.Add(2)
	go copyOne(a, b)
	go copyOne(b, a)
	wg.Wait()
}
