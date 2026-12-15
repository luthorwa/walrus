// Package update проверяет релизы Walrus и атомарно заменяет бинарник.
package update

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/luthorwa/walrus/internal/version"
)

const defaultLatestURL = "https://api.github.com/repos/luthorwa/walrus/releases/latest"

// Ограничения на размер ответов: без них подменённый или сломанный сервер
// мог бы отдать бесконечный поток и съесть память/диск.
const (
	maxReleaseBytes   = 1 << 20   // JSON последнего релиза
	maxChecksumsBytes = 1 << 20   // checksums.txt
	maxBinaryBytes    = 128 << 20 // бинарник walrus (~25 МБ)
)

type Asset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type Release struct {
	TagName string  `json:"tag_name"`
	Assets  []Asset `json:"assets"`
}

type CheckResult struct {
	Current       string
	Latest        string
	Available     bool
	AssetName     string
	DownloadURL   string
	ChecksumURL   string
	AssetChecksum string
}

// Client — минимальный клиент GitHub Releases API. URL и окружение можно
// переопределить для локального тестирования обновления.
type Client struct {
	HTTPClient     *http.Client
	LatestURL      string
	GOOS           string
	GOARCH         string
	CurrentVersion string
	Executable     func() (string, error)
}

func New() *Client {
	url := strings.TrimSpace(os.Getenv("WALRUS_UPDATE_URL"))
	if url == "" {
		url = defaultLatestURL
	}
	return &Client{
		HTTPClient:     &http.Client{Timeout: 60 * time.Second},
		LatestURL:      url,
		GOOS:           runtime.GOOS,
		GOARCH:         runtime.GOARCH,
		CurrentVersion: version.ReleaseTag(),
		Executable:     os.Executable,
	}
}

func (c *Client) normalize() {
	if c.HTTPClient == nil {
		c.HTTPClient = &http.Client{Timeout: 60 * time.Second}
	}
	if c.LatestURL == "" {
		c.LatestURL = defaultLatestURL
	}
	if c.GOOS == "" {
		c.GOOS = runtime.GOOS
	}
	if c.GOARCH == "" {
		c.GOARCH = runtime.GOARCH
	}
	if c.Executable == nil {
		c.Executable = os.Executable
	}
}

func (c *Client) Latest(ctx context.Context) (Release, error) {
	c.normalize()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.LatestURL, nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "walrus-updater")
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return Release{}, fmt.Errorf("запрос последнего релиза: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return Release{}, fmt.Errorf("последний релиз: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var rel Release
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxReleaseBytes)).Decode(&rel); err != nil {
		return Release{}, fmt.Errorf("разбор ответа релиза: %w", err)
	}
	if strings.TrimSpace(rel.TagName) == "" {
		return Release{}, errors.New("в ответе релиза нет tag_name")
	}
	return rel, nil
}

// Check сравнивает текущую версию с последним релизом и находит нужный asset.
func (c *Client) Check(ctx context.Context) (CheckResult, error) {
	c.normalize()
	rel, err := c.Latest(ctx)
	if err != nil {
		return CheckResult{}, err
	}
	latest := normalizeTag(rel.TagName)
	current := strings.TrimSpace(c.CurrentVersion)
	currentLabel := current
	if currentLabel == "" {
		currentLabel = "dev"
	}
	res := CheckResult{
		Current:   currentLabel,
		Latest:    latest,
		AssetName: fmt.Sprintf("walrus-%s-%s", c.GOOS, c.GOARCH),
	}
	available := current == ""
	if !available {
		cmp, err := compareVersions(latest, current)
		if err != nil {
			// Нестандартная локальная версия — считаем, что обновление доступно.
			available = true
		} else {
			available = cmp > 0
		}
	}
	res.Available = available

	for _, a := range rel.Assets {
		switch a.Name {
		case res.AssetName:
			res.DownloadURL = a.BrowserDownloadURL
		case "checksums.txt":
			res.ChecksumURL = a.BrowserDownloadURL
		}
	}
	if res.DownloadURL == "" {
		return res, fmt.Errorf("в релизе %s нет файла %s", latest, res.AssetName)
	}
	if res.ChecksumURL == "" {
		return res, fmt.Errorf("в релизе %s нет checksums.txt", latest)
	}
	return res, nil
}

func normalizeTag(tag string) string {
	t := strings.TrimSpace(tag)
	if t == "" || strings.HasPrefix(t, "v") {
		return t
	}
	return "v" + t
}

func parseVersion(tag string) ([3]int, error) {
	var out [3]int
	s := strings.TrimPrefix(strings.TrimSpace(tag), "v")
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return out, fmt.Errorf("некорректная версия %q", tag)
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, fmt.Errorf("некорректная версия %q", tag)
		}
		out[i] = n
	}
	return out, nil
}

func compareVersions(a, b string) (int, error) {
	va, err := parseVersion(a)
	if err != nil {
		return 0, err
	}
	vb, err := parseVersion(b)
	if err != nil {
		return 0, err
	}
	for i := 0; i < 3; i++ {
		if va[i] < vb[i] {
			return -1, nil
		}
		if va[i] > vb[i] {
			return 1, nil
		}
	}
	return 0, nil
}

func (c *Client) fetchBytes(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxChecksumsBytes))
}

func parseChecksums(data []byte) map[string]string {
	out := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		hash := strings.ToLower(fields[0])
		if len(hash) != 64 {
			continue
		}
		if _, err := hex.DecodeString(hash); err != nil {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		out[name] = hash
	}
	return out
}

// Install скачивает asset, проверяет SHA-256 и атомарно заменяет target.
func (c *Client) Install(ctx context.Context, res CheckResult, target string) error {
	c.normalize()
	if target == "" {
		return errors.New("не удалось определить путь к бинарнику walrus")
	}
	sumsRaw, err := c.fetchBytes(ctx, res.ChecksumURL)
	if err != nil {
		return fmt.Errorf("загрузка checksums.txt: %w", err)
	}
	sums := parseChecksums(sumsRaw)
	want := sums[res.AssetName]
	if want == "" {
		return fmt.Errorf("в checksums.txt нет суммы для %s", res.AssetName)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, res.DownloadURL, nil)
	if err != nil {
		return err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("загрузка %s: %w", res.AssetName, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("загрузка %s: HTTP %d", res.AssetName, resp.StatusCode)
	}

	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, ".walrus-update-*")
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("нет прав на обновление %s: запустите через sudo или установите walrus в каталог пользователя (~/.local/bin)", target)
		}
		return fmt.Errorf("создание временного файла рядом с %s: %w", target, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	h := sha256.New()
	written, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, maxBinaryBytes+1))
	if err != nil {
		_ = tmp.Close()
		return fmt.Errorf("загрузка %s: %w", res.AssetName, err)
	}
	if written > maxBinaryBytes {
		_ = tmp.Close()
		return fmt.Errorf("файл %s больше %d байт", res.AssetName, maxBinaryBytes)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("закрытие временного файла: %w", err)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		return fmt.Errorf("контрольная сумма %s не совпала: получено %s, ожидалось %s", res.AssetName, got, want)
	}
	mode := os.FileMode(0o755)
	if info, err := os.Stat(target); err == nil {
		mode = info.Mode().Perm()
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		return fmt.Errorf("chmod временного файла: %w", err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("нет прав на замену %s: запустите через sudo или установите walrus в каталог пользователя (~/.local/bin)", target)
		}
		return fmt.Errorf("замена %s: %w", target, err)
	}
	cleanup = false
	return nil
}

// ExecutablePath возвращает путь к текущему бинарнику.
func (c *Client) ExecutablePath() (string, error) {
	c.normalize()
	p, err := c.Executable()
	if err != nil {
		return "", err
	}
	if p == "" {
		return "", errors.New("пустой путь к исполняемому файлу")
	}
	return p, nil
}
