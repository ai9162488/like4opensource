// Package selfupdate checks a release manifest and downloads a verified installer.
package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ManifestURL is where the latest release manifest is published.
const ManifestURL = "https://web.like4likes.com/tool/latest.json"

// Release describes one published installer.
type Release struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
	Notes   string `json:"notes"`
}

var (
	// allowInsecure lets tests use plain-http httptest servers.
	allowInsecure = false
	// maxDownload caps the installer size in bytes.
	maxDownload int64 = 200 << 20
)

// parseVersion parses MAJOR.MINOR.PATCH with an optional leading "v".
func parseVersion(s string) ([3]int, bool) {
	var v [3]int
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "v")
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		if p == "" {
			return v, false
		}
		for _, c := range p {
			if c < '0' || c > '9' {
				return v, false
			}
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

func isNewer(remote, current string) bool {
	r, ok := parseVersion(remote)
	if !ok {
		return false
	}
	c, ok := parseVersion(current)
	if !ok {
		return false
	}
	for i := range r {
		if r[i] != c[i] {
			return r[i] > c[i]
		}
	}
	return false
}

// Check fetches the manifest at url and returns the release when it is newer
// than current. It returns nil, nil when there is nothing newer (including a
// malformed version on either side).
func Check(ctx context.Context, url, current string) (*Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("selfupdate: manifest status %d", resp.StatusCode)
	}
	var rel Release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel); err != nil {
		return nil, fmt.Errorf("selfupdate: manifest: %w", err)
	}
	if !isNewer(rel.Version, current) {
		return nil, nil
	}
	return &rel, nil
}

func fileName(u *url.URL, version string) string {
	name := path.Base(u.Path)
	if name == "" || name == "." || name == "/" || strings.ContainsAny(name, `\/:`) || strings.Contains(name, "..") {
		return "Like4LikesTool-setup-" + strings.TrimPrefix(strings.TrimSpace(version), "v") + ".exe"
	}
	return name
}

// Download streams the installer into dir, verifies its SHA-256 and returns
// the final path. The partial file is removed on any failure.
func Download(ctx context.Context, rel *Release, dir string) (string, error) {
	if rel == nil {
		return "", errors.New("selfupdate: nil release")
	}
	u, err := url.Parse(rel.URL)
	if err != nil || u.Host == "" {
		return "", errors.New("selfupdate: invalid installer URL")
	}
	if u.Scheme != "https" && !(allowInsecure && u.Scheme == "http") {
		return "", errors.New("selfupdate: installer URL must be https")
	}
	want := strings.ToLower(strings.TrimSpace(rel.SHA256))
	if b, err := hex.DecodeString(want); err != nil || len(b) != sha256.Size {
		return "", errors.New("selfupdate: invalid sha256 in manifest")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	final := filepath.Join(dir, fileName(u, rel.Version))
	part := final + ".part"

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rel.URL, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("selfupdate: download status %d", resp.StatusCode)
	}
	if resp.ContentLength > maxDownload {
		return "", errors.New("selfupdate: installer too large")
	}

	f, err := os.Create(part)
	if err != nil {
		return "", err
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(part)
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxDownload+1))
	if err != nil {
		return "", err
	}
	if n > maxDownload {
		return "", errors.New("selfupdate: installer too large")
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return "", errors.New("selfupdate: sha256 mismatch")
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(part, final); err != nil {
		return "", err
	}
	ok = true
	return final, nil
}

// RunInstaller starts the installer silently and returns without waiting.
// The caller should quit the app afterwards.
func RunInstaller(path string) error {
	return exec.Command(path, "/S").Start()
}
