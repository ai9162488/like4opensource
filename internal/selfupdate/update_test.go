package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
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

func TestRedirectDowngradeRefused(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"version":"9.9.9"}`)
	}))
	defer plain.Close()
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/x.exe", http.StatusFound)
	}))
	defer tls.Close()
	oldT := baseTransport
	baseTransport = tls.Client().Transport
	allowInsecure = false
	defer func() { baseTransport = oldT; allowInsecure = true }()

	if rel, err := Check(context.Background(), tls.URL, "1.0.0"); err == nil || rel != nil {
		t.Fatalf("manifest downgrade must fail: %v %v", rel, err)
	}
	rel := &Release{Version: "1.0.0", URL: tls.URL + "/a.exe", SHA256: sum([]byte(`{"version":"9.9.9"}`))}
	dir := t.TempDir()
	if _, err := Download(context.Background(), rel, dir); err == nil {
		t.Fatal("download downgrade must fail")
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Fatal("files left")
	}
}

func TestCheckRequiresHTTPS(t *testing.T) {
	allowInsecure = false
	defer func() { allowInsecure = true }()
	if _, err := Check(context.Background(), "http://example.com/latest.json", "1.0.0"); err == nil {
		t.Fatal("http manifest must be rejected")
	}
}

func TestRedirectLimit(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, srv.URL+"/again", http.StatusFound)
	}))
	defer srv.Close()
	if _, err := Check(context.Background(), srv.URL, "1.0.0"); err == nil {
		t.Fatal("want redirect limit error")
	}
}

func TestFileName(t *testing.T) {
	for raw, want := range map[string]string{
		"https://h/a/../b.exe":           "b.exe",
		"https://h/%2e%2e%2fx.exe":       "x.exe",
		"https://h/dl/a.exe?f=..\\c.exe": "a.exe",
		"https://h/setup.msi":            "Like4LikesTool-setup-1.2.0.exe",
		"https://h/setup":                "Like4LikesTool-setup-1.2.0.exe",
		"https://h/nul.exe":              "Like4LikesTool-setup-1.2.0.exe",
		"https://h/COM1.exe":             "Like4LikesTool-setup-1.2.0.exe",
		"https://h/lpt9.EXE":             "Like4LikesTool-setup-1.2.0.exe",
		"https://h/..%5Cx.exe":           "Like4LikesTool-setup-1.2.0.exe",
		"https://h/nul%20.exe":           "Like4LikesTool-setup-1.2.0.exe",
		"https://h/com0.exe":             "Like4LikesTool-setup-1.2.0.exe",
		"https://h/LPT0.exe":             "Like4LikesTool-setup-1.2.0.exe",
		"https://h/COM%C2%B9.exe":        "Like4LikesTool-setup-1.2.0.exe",
		"https://h/lpt%C2%B2.exe":        "Like4LikesTool-setup-1.2.0.exe",
		"https://h/con..exe":             "Like4LikesTool-setup-1.2.0.exe",
		"https://h/":                     "Like4LikesTool-setup-1.2.0.exe",
	} {
		u, _ := url.Parse(raw)
		if got := fileName(u, "v1.2.0"); got != want {
			t.Errorf("%s: got %q want %q", raw, got, want)
		}
	}
}

func TestDownloadChunkedOversize(t *testing.T) {
	old := maxDownload
	maxDownload = 10
	defer func() { maxDownload = old }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for i := 0; i < 5; i++ {
			w.Write([]byte("0123456789"))
			w.(http.Flusher).Flush()
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	rel := &Release{Version: "1.0.0", URL: srv.URL + "/a.exe", SHA256: sum(nil)}
	if _, err := Download(context.Background(), rel, dir); err == nil {
		t.Fatal("want size error")
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Fatal("files left")
	}
}

func TestDownloadRejectsBadVersion(t *testing.T) {
	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true }))
	defer srv.Close()
	for _, v := range []string{"1.2.0\\..\\x", "../1.2.0", "", "1.2", "x"} {
		rel := &Release{Version: v, URL: srv.URL + "/", SHA256: sum(nil)}
		if _, err := Download(context.Background(), rel, t.TempDir()); err == nil {
			t.Fatalf("version %q must be rejected", v)
		}
	}
	if hit {
		t.Fatal("no request expected")
	}
}

func TestGenerationFor(t *testing.T) {
	gens := func(pairs ...string) *Release {
		r := &Release{}
		for i := 0; i+1 < len(pairs); i += 2 {
			r.Generations = append(r.Generations, Generation{Name: pairs[i], From: pairs[i+1]})
		}
		return r
	}
	for _, tc := range []struct {
		name string
		rel  *Release
		cur  string
		want string
	}{
		{"nil manifest", nil, "0.1.1", "like4likes_1"},
		{"no marks", gens(), "0.1.1", "like4likes_1"},
		{"below the first mark", gens("like4likes_2", "0.1.2"), "0.1.1", "like4likes_1"},
		{"at the mark", gens("like4likes_2", "0.1.2"), "0.1.2", "like4likes_2"},
		{"above the mark", gens("like4likes_2", "0.1.2"), "0.2.0", "like4likes_2"},
		{"numeric compare", gens("like4likes_2", "0.1.9"), "0.1.10", "like4likes_2"},
		{"numeric compare below", gens("like4likes_2", "0.1.10"), "0.1.9", "like4likes_1"},
		{"highest mark wins, any order", gens("like4likes_3", "0.2.0", "like4likes_2", "0.1.2"), "0.2.5", "like4likes_3"},
		{"middle mark", gens("like4likes_3", "0.2.0", "like4likes_2", "0.1.2"), "0.1.5", "like4likes_2"},
		{"malformed marks skipped", gens("like4likes_2", "x.y", "", "0.1.0", "like4likes_3", "0.1.2"), "0.1.5", "like4likes_3"},
		{"empty name skipped", gens("", "0.1.0"), "0.1.5", "like4likes_1"},
		{"v prefix", gens("like4likes_2", "v0.1.2"), "v0.1.2", "like4likes_2"},
		{"unparsable own version", gens("like4likes_2", "0.1.2"), "dev", "like4likes_1"},
	} {
		if got := GenerationFor(tc.rel, tc.cur); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}

func TestMandatory(t *testing.T) {
	for _, tc := range []struct {
		min, cur string
		want     bool
	}{
		{"", "0.1.1", false},
		{"0.1.2", "0.1.1", true},
		{"0.1.2", "0.1.2", false},
		{"0.1.2", "0.1.3", false},
		{"0.1.10", "0.1.9", true},
		{"0.1.9", "0.1.10", false},
		{"garbage", "0.1.1", false},
		{"0.1.2", "dev", false},
	} {
		if got := Mandatory(&Release{MinVersion: tc.min}, tc.cur); got != tc.want {
			t.Errorf("min %q cur %q: got %v want %v", tc.min, tc.cur, got, tc.want)
		}
	}
	if Mandatory(nil, "0.1.1") {
		t.Error("nil manifest must not be mandatory")
	}
}

func TestFetchReturnsManifestEvenWhenNotNewer(t *testing.T) {
	srv := manifestServer(t, `{"version":"0.1.1","min_version":"0.1.1","generations":[{"name":"like4likes_2","from":"0.1.1"}]}`)
	rel, err := Fetch(context.Background(), srv.URL)
	if err != nil || rel == nil {
		t.Fatalf("Fetch: %v %v", rel, err)
	}
	if rel.MinVersion != "0.1.1" || len(rel.Generations) != 1 || rel.Generations[0] != (Generation{"like4likes_2", "0.1.1"}) {
		t.Fatalf("manifest %+v", rel)
	}
	if got, _ := Check(context.Background(), srv.URL, "0.1.1"); got != nil {
		t.Fatal("Check must still return nil when not newer")
	}
	if _, err := Fetch(context.Background(), "http://example.com/x.json"); err == nil {
		t.Fatal("Fetch must refuse plain http")
	}
}

func TestGenerationForIgnoresBadNames(t *testing.T) {
	rel := &Release{Generations: []Generation{
		{Name: "like4likes_2\n", From: "0.1.0"}, // trailing newline is trimmed: valid
		{Name: "foo", From: "0.1.1"},
		{Name: "like4likes_", From: "0.1.2"},
		{Name: "Like4likes_9", From: "0.1.3"},
		{Name: "like4likes_3x", From: "0.1.4"},
	}}
	if got := GenerationFor(rel, "0.2.0"); got != "like4likes_2" {
		t.Fatalf("got %q", got)
	}
	if got := GenerationFor(&Release{Generations: []Generation{{Name: "foo", From: "0.1.0"}}}, "0.2.0"); got != "like4likes_1" {
		t.Fatalf("got %q", got)
	}
}

func TestDownloadReportsProgress(t *testing.T) {
	payload := []byte(strings.Repeat("x", 100000))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
		w.Write(payload)
	}))
	defer srv.Close()
	rel := &Release{Version: "1.2.0", URL: srv.URL + "/Setup-1.2.0.exe", SHA256: sum(payload)}
	var last, total int64
	calls := 0
	_, err := DownloadProgress(context.Background(), rel, t.TempDir(), func(done, size int64) {
		if done < last {
			t.Errorf("progress went back: %d after %d", done, last)
		}
		last, total = done, size
		calls++
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls == 0 || last != int64(len(payload)) || total != int64(len(payload)) {
		t.Fatalf("calls %d last %d total %d", calls, last, total)
	}
}
