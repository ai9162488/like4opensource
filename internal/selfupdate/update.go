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
	"regexp"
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
	// MinVersion is the oldest tool version still allowed to fetch tasks
	// ("" when none is required).
	MinVersion string `json:"min_version"`
	// Generations are the marks the site adds when a release is published
	// as mandatory: a tool runs generation Name from version From on.
	Generations []Generation `json:"generations"`
}

// Generation names the tool generation that starts at version From.
type Generation struct {
	Name string `json:"name"`
	From string `json:"from"`
}

// defaultGeneration is what a tool sends when no mark applies to it; it
// must equal l4l.ToolAPI (a test keeps the two in step).
const defaultGeneration = "like4likes_1"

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

// compareVersions orders two versions numerically (-1, 0, 1); ok is false
// when either one is malformed.
func compareVersions(a, b string) (cmp int, ok bool) {
	x, ok1 := parseVersion(a)
	y, ok2 := parseVersion(b)
	if !ok1 || !ok2 {
		return 0, false
	}
	for i := range x {
		if x[i] != y[i] {
			if x[i] > y[i] {
				return 1, true
			}
			return -1, true
		}
	}
	return 0, true
}

func isNewer(remote, current string) bool {
	c, ok := compareVersions(remote, current)
	return ok && c > 0
}

var generationName = regexp.MustCompile(`^like4likes_\d+$`)

// ValidVersion reports whether s is a MAJOR.MINOR.PATCH version.
func ValidVersion(s string) bool {
	_, ok := parseVersion(s)
	return ok
}

// GenerationFor is the tool generation for a tool running version current:
// the name of the mark with the highest From that is not above current.
// Malformed marks are skipped; with no mark that applies, or no manifest,
// it is "like4likes_1".
func GenerationFor(rel *Release, current string) string {
	best, name := "", defaultGeneration
	if rel == nil {
		return name
	}
	for _, g := range rel.Generations {
		if !generationName.MatchString(strings.TrimSpace(g.Name)) {
			continue
		}
		if c, ok := compareVersions(g.From, current); !ok || c > 0 {
			continue
		}
		if best != "" {
			if c, _ := compareVersions(g.From, best); c <= 0 {
				continue
			}
		}
		best, name = g.From, strings.TrimSpace(g.Name)
	}
	return name
}

// Mandatory reports whether the manifest requires a newer tool than
// current (min_version above it). A missing or malformed value is false.
func Mandatory(rel *Release, current string) bool {
	return rel != nil && isNewer(rel.MinVersion, current)
}

// Fetch downloads the release manifest at manifestURL (https only), whatever
// version it names.
func Fetch(ctx context.Context, manifestURL string) (*Release, error) {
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
	return &rel, nil
}

// Newer returns rel when its version is newer than current, else nil
// (including a malformed version on either side).
func Newer(rel *Release, current string) *Release {
	if rel == nil || !isNewer(rel.Version, current) {
		return nil
	}
	return rel
}

// Check fetches the manifest at manifestURL and returns the release when it is newer
// than current. It returns nil, nil when there is nothing newer (including a
// malformed version on either side).
func Check(ctx context.Context, manifestURL, current string) (*Release, error) {
	rel, err := Fetch(ctx, manifestURL)
	if err != nil {
		return nil, err
	}
	return Newer(rel, current), nil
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
	return DownloadProgress(ctx, rel, dir, nil)
}

// DownloadProgress is Download that also calls progress (when not nil) with
// the bytes received so far and the size the server announced (-1 when
// unknown), from the downloading goroutine.
func DownloadProgress(ctx context.Context, rel *Release, dir string, progress func(done, total int64)) (string, error) {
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
	var w io.Writer = io.MultiWriter(f, h)
	if progress != nil {
		w = &progressWriter{w: w, total: resp.ContentLength, fn: progress}
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, maxDownload+1))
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

// progressWriter passes writes on and reports the running byte count.
type progressWriter struct {
	w     io.Writer
	done  int64
	total int64
	fn    func(done, total int64)
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	p.done += int64(n)
	p.fn(p.done, p.total)
	return n, err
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
