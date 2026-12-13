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

// baseTransport is shared by all requests; tests replace it to trust a TLS test server.
var baseTransport http.RoundTripper = &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	TLSHandshakeTimeout:   30 * time.Second,
	ResponseHeaderTimeout: 30 * time.Second,
}

// newClient returns a client that never follows a redirect off https
// (unless allowInsecure) and stops after 5 hops.
func newClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:   timeout,
		Transport: baseTransport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("selfupdate: too many redirects")
			}
			if req.URL.Scheme != "https" && !allowInsecure {
				return errors.New("selfupdate: redirect to non-https URL refused")
			}
			return nil
		},
	}
}

func requireHTTPS(u *url.URL) error {
	if u.Host == "" {
		return errors.New("selfupdate: invalid URL")
	}
	if u.Scheme != "https" && !(allowInsecure && u.Scheme == "http") {
		return errors.New("selfupdate: URL must be https")
	}
	return nil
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

// Check fetches the manifest at manifestURL and returns the release when it is newer
// than current. It returns nil, nil when there is nothing newer (including a
// malformed version on either side).
func Check(ctx context.Context, manifestURL, current string) (*Release, error) {
	mu, err := url.Parse(manifestURL)
	if err != nil {
		return nil, err
	}
	if err := requireHTTPS(mu); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := newClient(30 * time.Second).Do(req)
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

var deviceNames = map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true}

func safeName(name string) bool {
	if name == "" || !strings.HasSuffix(strings.ToLower(name), ".exe") || strings.Contains(name, "..") {
		return false
	}
	if strings.ContainsAny(name, "\\/:*?\"<>|") {
		return false
	}
	for _, c := range name {
		if c < 0x20 {
			return false
		}
	}
	stem := strings.TrimRight(strings.ToUpper(name[:strings.IndexByte(name, '.')]), " .")
	if stem == "" || deviceNames[stem] {
		return false
	}
	if r := []rune(stem); len(r) == 4 && (string(r[:3]) == "COM" || string(r[:3]) == "LPT") &&
		(r[3] >= '0' && r[3] <= '9' || r[3] == '\u00b9' || r[3] == '\u00b2' || r[3] == '\u00b3') {
		return false
	}
	return true
}

func fileName(u *url.URL, version string) string {
	if name := path.Base(u.Path); safeName(name) {
		return name
	}
	return "Like4LikesTool-setup-" + strings.TrimPrefix(strings.TrimSpace(version), "v") + ".exe"
}

// Download streams the installer into dir, verifies its SHA-256 and returns
// the final path. The partial file is removed on any failure.
func Download(ctx context.Context, rel *Release, dir string) (string, error) {
	if rel == nil {
		return "", errors.New("selfupdate: nil release")
	}
	if _, ok := parseVersion(rel.Version); !ok {
		return "", errors.New("selfupdate: invalid release version")
	}
	u, err := url.Parse(rel.URL)
	if err != nil {
		return "", errors.New("selfupdate: invalid installer URL")
	}
	if err := requireHTTPS(u); err != nil {
		return "", err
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
	resp, err := newClient(0).Do(req)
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

// InstallerArgs are the installer's arguments: silent, into dir. NSIS
// wants /D= last and unquoted, even when the path has spaces.
func InstallerArgs(dir string) string {
	return "/S /D=" + filepath.Clean(dir)
}

// RunInstaller starts the installer silently into dir (the folder of the
// running app) as a detached process and returns without waiting. The
// installer waits until the app has exited before it replaces the files,
// then starts the new version; the caller quits the app right after.
func RunInstaller(installerPath, dir string) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("selfupdate: no install folder")
	}
	cmd := installerCommand(installerPath, dir)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
