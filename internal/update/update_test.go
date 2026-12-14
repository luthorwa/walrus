package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func newReleaseServer(t *testing.T, assetName string, assetBody []byte, tag string, checksumOverride string) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(Release{
				TagName: tag,
				Assets: []Asset{
					{Name: assetName, BrowserDownloadURL: base + "/asset"},
					{Name: "checksums.txt", BrowserDownloadURL: base + "/checksums.txt"},
				},
			})
		case "/asset":
			_, _ = w.Write(assetBody)
		case "/checksums.txt":
			sum := checksumOverride
			if sum == "" {
				sum = sha256Hex(assetBody)
			}
			_, _ = w.Write([]byte(sum + "  " + assetName + "\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	srv = httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func testClient(srv *httptest.Server, target string, current string) *Client {
	return &Client{
		HTTPClient:     srv.Client(),
		LatestURL:      srv.URL + "/latest",
		GOOS:           "testos",
		GOARCH:         "testarch",
		CurrentVersion: current,
		Executable:     func() (string, error) { return target, nil },
	}
}

func TestCheckAndInstall(t *testing.T) {
	asset := []byte("new walrus binary\n")
	srv := newReleaseServer(t, "walrus-testos-testarch", asset, "v0.2.0", "")
	target := filepath.Join(t.TempDir(), "walrus")
	if err := os.WriteFile(target, []byte("old binary"), 0o700); err != nil {
		t.Fatalf("write target: %v", err)
	}
	c := testClient(srv, target, "v0.1.0")

	res, err := c.Check(context.Background())
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if !res.Available || res.Latest != "v0.2.0" || res.Current != "v0.1.0" ||
		res.AssetName != "walrus-testos-testarch" {
		t.Fatalf("CheckResult = %+v", res)
	}
	if err := c.Install(context.Background(), res, target); err != nil {
		t.Fatalf("Install: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read target: %v", err)
	}
	if string(got) != string(asset) {
		t.Fatalf("target = %q, ожидалось новое содержимое", got)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat target: %v", err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("mode = %o, ожидались сохранённые 0700", info.Mode().Perm())
	}
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(target), ".walrus-update-*"))
	if len(matches) != 0 {
		t.Fatalf("остались временные файлы: %v", matches)
	}
}

func TestCheckVersions(t *testing.T) {
	srv := newReleaseServer(t, "walrus-testos-testarch", []byte("bin"), "v0.2.0", "")
	target := filepath.Join(t.TempDir(), "walrus")

	res, err := testClient(srv, target, "v0.2.0").Check(context.Background())
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if res.Available {
		t.Fatalf("равная версия не должна считаться обновлением: %+v", res)
	}
	res, err = testClient(srv, target, "").Check(context.Background())
	if err != nil {
		t.Fatalf("Check dev: %v", err)
	}
	if !res.Available || res.Current != "dev" {
		t.Fatalf("dev-сборка должна видеть обновление: %+v", res)
	}
}

func TestInstallChecksumMismatchKeepsOldBinary(t *testing.T) {
	asset := []byte("new binary")
	srv := newReleaseServer(t, "walrus-testos-testarch", asset, "v0.2.0", strings.Repeat("0", 64))
	target := filepath.Join(t.TempDir(), "walrus")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatalf("write: %v", err)
	}
	c := testClient(srv, target, "v0.1.0")
	res, err := c.Check(context.Background())
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	err = c.Install(context.Background(), res, target)
	if err == nil || !strings.Contains(err.Error(), "контрольная сумма") {
		t.Fatalf("Install = %v, ожидалась ошибка контрольной суммы", err)
	}
	got, _ := os.ReadFile(target)
	if string(got) != "old" {
		t.Fatalf("при неверной сумме бинарник изменился: %q", got)
	}
}

func TestInstallErrors(t *testing.T) {
	t.Run("нет суммы для asset", func(t *testing.T) {
		srv := newReleaseServer(t, "walrus-testos-testarch", []byte("bin"), "v0.2.0", "")
		// Подменяем checksums.txt на чужое имя через отдельный сервер.
		other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(strings.Repeat("a", 64) + "  other-file\n"))
		}))
		defer other.Close()
		target := filepath.Join(t.TempDir(), "walrus")
		_ = os.WriteFile(target, []byte("old"), 0o755)
		c := testClient(srv, target, "v0.1.0")
		res, err := c.Check(context.Background())
		if err != nil {
			t.Fatalf("Check: %v", err)
		}
		res.ChecksumURL = other.URL
		err = c.Install(context.Background(), res, target)
		if err == nil || !strings.Contains(err.Error(), "нет суммы") {
			t.Fatalf("Install = %v", err)
		}
	})

	t.Run("checksums отвечает ошибкой", func(t *testing.T) {
		srv := newReleaseServer(t, "walrus-testos-testarch", []byte("bin"), "v0.2.0", "")
		errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer errSrv.Close()
		target := filepath.Join(t.TempDir(), "walrus")
		_ = os.WriteFile(target, []byte("old"), 0o755)
		c := testClient(srv, target, "v0.1.0")
		res, _ := c.Check(context.Background())
		res.ChecksumURL = errSrv.URL
		if err := c.Install(context.Background(), res, target); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
			t.Fatalf("Install = %v", err)
		}
	})

	t.Run("пустой target", func(t *testing.T) {
		c := &Client{}
		if err := c.Install(context.Background(), CheckResult{}, ""); err == nil {
			t.Fatal("пустой target должен давать ошибку")
		}
	})

	t.Run("несуществующий каталог target", func(t *testing.T) {
		asset := []byte("bin")
		srv := newReleaseServer(t, "walrus-testos-testarch", asset, "v0.2.0", "")
		target := filepath.Join(t.TempDir(), "missing", "walrus")
		c := testClient(srv, target, "v0.1.0")
		res, _ := c.Check(context.Background())
		if err := c.Install(context.Background(), res, target); err == nil {
			t.Fatal("Install в несуществующий каталог должен падать")
		}
	})

	t.Run("asset отвечает ошибкой", func(t *testing.T) {
		asset := []byte("bin")
		srv := newReleaseServer(t, "walrus-testos-testarch", asset, "v0.2.0", "")
		target := filepath.Join(t.TempDir(), "walrus")
		_ = os.WriteFile(target, []byte("old"), 0o755)
		c := testClient(srv, target, "v0.1.0")
		res, _ := c.Check(context.Background())
		res.DownloadURL = srv.URL + "/missing"
		if err := c.Install(context.Background(), res, target); err == nil || !strings.Contains(err.Error(), "HTTP 404") {
			t.Fatalf("Install = %v", err)
		}
	})
}

func TestLatestAndCheckErrors(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		wantSub string
	}{
		{"http error", http.StatusInternalServerError, "boom", "HTTP 500"},
		{"invalid json", http.StatusOK, "not json", "разбор"},
		{"empty tag", http.StatusOK, `{"tag_name":"","assets":[]}`, "tag_name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			c := &Client{HTTPClient: srv.Client(), LatestURL: srv.URL, GOOS: "testos", GOARCH: "testarch"}
			_, err := c.Check(context.Background())
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("Check = %v, ожидалось %q", err, tc.wantSub)
			}
		})
	}

	t.Run("нет asset под платформу", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(Release{TagName: "v1.0.0", Assets: []Asset{{Name: "checksums.txt"}}})
		}))
		defer srv.Close()
		c := &Client{HTTPClient: srv.Client(), LatestURL: srv.URL, GOOS: "plan9", GOARCH: "mips"}
		if _, err := c.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "walrus-plan9-mips") {
			t.Fatalf("Check = %v", err)
		}
	})

	t.Run("нет checksums.txt", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(Release{TagName: "v1.0.0", Assets: []Asset{{
				Name:               "walrus-testos-testarch",
				BrowserDownloadURL: "http://example.invalid/asset",
			}}})
		}))
		defer srv.Close()
		c := &Client{HTTPClient: srv.Client(), LatestURL: srv.URL, GOOS: "testos", GOARCH: "testarch"}
		if _, err := c.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "checksums.txt") {
			t.Fatalf("Check = %v", err)
		}
	})

	t.Run("сетевая ошибка", func(t *testing.T) {
		c := &Client{LatestURL: "http://127.0.0.1:1/latest", GOOS: "testos", GOARCH: "testarch"}
		if _, err := c.Check(context.Background()); err == nil {
			t.Fatal("ожидалась сетевая ошибка")
		}
	})

	t.Run("не удалось получить путь к бинарнику", func(t *testing.T) {
		c := &Client{Executable: func() (string, error) { return "", errors.New("no exe") }}
		if _, err := c.ExecutablePath(); err == nil {
			t.Fatal("ожидалась ошибка Executable")
		}
		c.Executable = func() (string, error) { return "", nil }
		if _, err := c.ExecutablePath(); err == nil {
			t.Fatal("пустой путь должен давать ошибку")
		}
	})
}

func TestVersionHelpersAndChecksums(t *testing.T) {
	if normalizeTag("1.2.3") != "v1.2.3" || normalizeTag(" v1.2.3 ") != "v1.2.3" {
		t.Fatal("normalizeTag работает неверно")
	}
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"v1.2.3", "v1.2.2", 1},
		{"v1.2.2", "v1.2.3", -1},
		{"v1.2.3", "1.2.3", 0},
		{"v2.0", "v1.9.9", 1},
		{"v1.0.0-rc1", "v1.0.0", 0},
	} {
		got, err := compareVersions(tc.a, tc.b)
		if err != nil || got != tc.want {
			t.Fatalf("compareVersions(%q, %q) = (%d, %v), ожидалось %d", tc.a, tc.b, got, err, tc.want)
		}
	}
	if _, err := parseVersion("vabc"); err == nil {
		t.Fatal("некорректная версия должна давать ошибку")
	}
	if _, err := parseVersion("v1.2.3.4"); err == nil {
		t.Fatal("слишком много компонентов версии")
	}
	sums := parseChecksums([]byte("not a checksum\n" +
		strings.Repeat("A", 64) + "  walrus-testos-testarch\n" +
		strings.Repeat("b", 64) + " *walrus-other\n"))
	if sums["walrus-testos-testarch"] != strings.Repeat("a", 64) {
		t.Fatalf("parseChecksums = %v", sums)
	}
	if sums["walrus-other"] != strings.Repeat("b", 64) {
		t.Fatalf("parseChecksums со звёздочкой = %v", sums)
	}
}

func TestInstallPermissionError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("под root проверка прав недоступна")
	}
	asset := []byte("bin")
	srv := newReleaseServer(t, "walrus-testos-testarch", asset, "v0.2.0", "")
	dir := t.TempDir()
	target := filepath.Join(dir, "walrus")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	c := testClient(srv, target, "v0.1.0")
	res, err := c.Check(context.Background())
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	err = c.Install(context.Background(), res, target)
	if err == nil || !strings.Contains(err.Error(), "нет прав") {
		t.Fatalf("Install без прав = %v, ожидалась подсказка про права", err)
	}
}
