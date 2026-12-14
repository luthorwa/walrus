package docker

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestNewClient_InvalidDockerHost(t *testing.T) {
	t.Setenv("DOCKER_HOST", "tcp://[::1")
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_CERT_PATH", "")
	c, err := NewClient()
	if err == nil {
		if c != nil {
			_ = c.Close()
		}
		t.Fatal("NewClient с некорректным DOCKER_HOST должен возвращать ошибку")
	}
	if !errors.Is(err, ErrDockerUnavailable) {
		t.Fatalf("err = %v, ожидался ErrDockerUnavailable", err)
	}
}

func TestRedactedError_WrapsOriginal(t *testing.T) {
	inner := errors.New("cannot parse postgres://user:secret@host/db")
	dsn := "postgres://user:secret@host/db"
	safe := redactDSN(dsn)
	wrapped := redactedError{err: inner, dsn: dsn, safe: safe}
	if strings.Contains(wrapped.Error(), "secret") {
		t.Fatalf("пароль остался в тексте ошибки: %q", wrapped.Error())
	}
	if !strings.Contains(wrapped.Error(), "postgres://user:xxxxx@host/db") {
		t.Fatalf("в ошибке нет замаскированного DSN: %q", wrapped.Error())
	}
	if !errors.Is(wrapped, inner) {
		t.Fatal("Unwrap должен сохранять исходную ошибку для errors.Is")
	}

	// Без DSN и при совпадающем safe сообщение не меняется.
	plain := redactedError{err: inner}
	if plain.Error() != inner.Error() {
		t.Fatalf("Error без DSN изменился: %q", plain.Error())
	}
	same := redactedError{err: inner, dsn: "x", safe: "x"}
	if same.Error() != inner.Error() {
		t.Fatalf("Error при dsn==safe изменился: %q", same.Error())
	}
}

func TestNetworkDisconnect_ForceDisconnectedAPIError(t *testing.T) {
	requests := 0
	c := testUnitClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/containers/demo/json":
			writeStdJSON(w, http.StatusOK, map[string]string{"Id": "cid"})
		case r.Method == http.MethodGet:
			requests++
			writeStdJSON(w, http.StatusOK, map[string]any{
				"Id":         "net1",
				"Containers": map[string]any{}, // уже отключён
			})
		default:
			writeStdErr(w, http.StatusInternalServerError, "not connected")
		}
	})
	if err := c.NetworkDisconnect(context.Background(), "net1", "demo", true); err != nil {
		t.Fatalf("force=true для уже отключённого контейнера должен глотать ошибку API: %v", err)
	}
	if requests < 2 {
		t.Fatalf("ожидались inspect сети и isConnected, получено %d запросов", requests)
	}
}

func TestNetworkDisconnect_IsConnectedInspectError(t *testing.T) {
	networkInspects := 0
	c := testUnitClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/containers/demo/json":
			writeStdJSON(w, http.StatusOK, map[string]string{"Id": "cid"})
		case "/networks/net1":
			networkInspects++
			if networkInspects == 1 {
				writeStdJSON(w, http.StatusOK, map[string]any{"Id": "net1", "Containers": map[string]any{}})
				return
			}
			writeStdErr(w, http.StatusInternalServerError, "inspect failed")
		default:
			writeStdErr(w, http.StatusNotFound, "unexpected")
		}
	})
	err := c.NetworkDisconnect(context.Background(), "net1", "demo", false)
	if !errors.Is(err, ErrNetworkOperation) {
		t.Fatalf("err = %v, ожидался ErrNetworkOperation из isConnected", err)
	}
}

func TestNetworkDisconnect_IsConnectedNotFound(t *testing.T) {
	networkInspects := 0
	c := testUnitClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/containers/demo/json":
			writeStdJSON(w, http.StatusOK, map[string]string{"Id": "cid"})
		case "/networks/net1":
			networkInspects++
			if networkInspects == 1 {
				writeStdJSON(w, http.StatusOK, map[string]any{"Id": "net1", "Containers": map[string]any{}})
				return
			}
			writeStdErr(w, http.StatusNotFound, "gone")
		default:
			writeStdErr(w, http.StatusNotFound, "unexpected")
		}
	})
	err := c.NetworkDisconnect(context.Background(), "net1", "demo", false)
	if !errors.Is(err, ErrNetworkNotFound) {
		t.Fatalf("err = %v, ожидался ErrNetworkNotFound из isConnected", err)
	}
}
