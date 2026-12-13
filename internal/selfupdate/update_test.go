package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func init() { allowInsecure = true }

func manifestServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCheckNewer(t *testing.T) {
	srv := manifestServer(t, `{"version":"v1.2.0","url":"https://x/y.exe","sha256":"ab","notes":"n"}`)
	rel, err := Check(context.Background(), srv.URL, "1.1.9")
	if err != nil || rel == nil {
		t.Fatalf("want release, got %v %v", rel, err)
	}
	if rel.Version != "v1.2.0" || rel.Notes != "n" {
		t.Fatalf("bad release %+v", rel)
	}
	// numeric, not lexical: 1.10.0 > 1.9.0
	srv2 := manifestServer(t, `{"version":"1.10.0"}`)
	if rel, _ := Check(context.Background(), srv2.URL, "v1.9.0"); rel == nil {
		t.Fatal("1.10.0 should be newer than 1.9.0")
	}
}

func TestCheckSame(t *testing.T) {
	for _, tc := range []struct{ remote, cur string }{
		{"1.0.0", "1.0.0"}, {"v1.0.0", "1.0.0"}, {"0.9.0", "1.0.0"}, {"garbage", "1.0.0"}, {"1.0", "1.0.0"}, {"", "1.0.0"},
	} {
		srv := manifestServer(t, fmt.Sprintf(`{"version":%q}`, tc.remote))
		rel, err := Check(context.Background(), srv.URL, tc.cur)
		if rel != nil || err != nil {
			t.Fatalf("%+v: want nil,nil got %v %v", tc, rel, err)
		}
	}
}

func TestCheckHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	if _, err := Check(context.Background(), srv.URL, "1.0.0"); err == nil {
		t.Fatal("want error on 404")
	}
}

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func TestDownloadOK(t *testing.T) {
	payload := []byte("installer-bytes")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(payload) }))
	defer srv.Close()
	dir := t.TempDir()
	rel := &Release{Version: "1.2.0", URL: srv.URL + "/dl/Setup-1.2.0.exe", SHA256: strings.ToUpper(sum(payload))}
	p, err := Download(context.Background(), rel, dir)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(p) != "Setup-1.2.0.exe" {
		t.Fatalf("name %s", p)
	}
	if b, _ := os.ReadFile(p); string(b) != string(payload) {
		t.Fatal("content")
	}
	if _, err := os.Stat(p + ".part"); !os.IsNotExist(err) {
		t.Fatal(".part left")
	}
}

func TestDownloadFallbackName(t *testing.T) {
	payload := []byte("x")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(payload) }))
	defer srv.Close()
	rel := &Release{Version: "v1.2.0", URL: srv.URL + "/", SHA256: sum(payload)}
	p, err := Download(context.Background(), rel, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(p) != "Like4LikesTool-setup-1.2.0.exe" {
		t.Fatalf("name %s", p)
	}
}

func TestDownloadHashMismatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("tampered")) }))
	defer srv.Close()
	dir := t.TempDir()
	rel := &Release{Version: "1.2.0", URL: srv.URL + "/a.exe", SHA256: sum([]byte("genuine"))}
	if p, err := Download(context.Background(), rel, dir); err == nil || p != "" {
		t.Fatalf("want error, got %q %v", p, err)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 0 {
		t.Fatalf("files left: %v", ents)
	}
}

func TestDownloadRejectsInsecureAndBad(t *testing.T) {
	allowInsecure = false
	defer func() { allowInsecure = true }()
	rel := &Release{Version: "1.0.0", URL: "http://example.com/a.exe", SHA256: sum(nil)}
	if _, err := Download(context.Background(), rel, t.TempDir()); err == nil {
		t.Fatal("http must be rejected")
	}
	allowInsecure = true
	rel = &Release{Version: "1.0.0", URL: "https://example.com/a.exe", SHA256: "nothex"}
	if _, err := Download(context.Background(), rel, t.TempDir()); err == nil {
		t.Fatal("bad sha must be rejected")
	}
}

func TestDownloadTooLargeAndCancel(t *testing.T) {
	old := maxDownload
	maxDownload = 10
	defer func() { maxDownload = old }()
	big := []byte(strings.Repeat("a", 100))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(big) }))
	defer srv.Close()
	dir := t.TempDir()
	rel := &Release{Version: "1.0.0", URL: srv.URL + "/a.exe", SHA256: sum(big)}
	if _, err := Download(context.Background(), rel, dir); err == nil {
		t.Fatal("want size error")
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Fatal("files left")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Download(ctx, rel, dir); err == nil {
		t.Fatal("want ctx error")
	}
}
