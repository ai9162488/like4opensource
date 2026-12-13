package fb

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"like4likes-tool/internal/netx"
)

const testUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) TestAgent/1.0"

// fakeFB serves every Facebook host from one httptest server and records
// the requests it saw. Every request is checked for a token in its URL:
// the token must travel only in the Authorization header.
type fakeFB struct {
	mu   sync.Mutex
	seen []*http.Request
	srv  *httptest.Server
}

func newFakeFB(t *testing.T, h func(w http.ResponseWriter, r *http.Request)) *fakeFB {
	t.Helper()
	f := &fakeFB{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tok := strings.TrimPrefix(r.Header.Get("Authorization"), "OAuth "); tok != "" &&
			(strings.Contains(r.URL.RawQuery, tok) || strings.Contains(r.URL.Path, tok)) {
			t.Errorf("access token in URL: %s", r.URL.Path)
		}
		if strings.Contains(r.URL.RawQuery, "EAA") || strings.Contains(r.URL.Path, "EAA") {
			t.Errorf("token-shaped value in URL: %s", r.URL.Path)
		}
		f.mu.Lock()
		f.seen = append(f.seen, r.Clone(context.Background()))
		f.mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeFB) hosts() Hosts {
	return Hosts{Graph: f.srv.URL, GraphBeta: f.srv.URL, WWW: f.srv.URL, Mobile: f.srv.URL}
}

func (f *fakeFB) requests() []*http.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*http.Request(nil), f.seen...)
}

func newTestSession(kind LoginKind, secret string, h Hosts) *Session {
	s := NewSession(kind, secret, testUA, &http.Client{Timeout: 5 * time.Second})
	s.Hosts = h
	return s
}

func TestCookieUID(t *testing.T) {
	s := NewSession(LoginCookie, "c_user=61553208874419; xs=38%3Ak", testUA, nil)
	if s.UID != "61553208874419" {
		t.Fatalf("uid %q", s.UID)
	}
	if s.Cookie != "c_user=61553208874419; xs=38%3Ak" || s.Token != "" {
		t.Fatalf("cookie %q token %q", s.Cookie, s.Token)
	}
	if s.Hosts != DefaultHosts || s.HTTP == nil || s.UserAgent != testUA {
		t.Fatalf("defaults not applied: %+v", s)
	}
	if NewSession(LoginCookie, "xs=1; datr=2", testUA, nil).UID != "" {
		t.Fatal("uid without c_user")
	}
	if got := NewSession(LoginCookie, " datr=2;c_user=100012345 ;xs=1 ", testUA, nil).UID; got != "100012345" {
		t.Fatalf("spaced cookie uid %q", got)
	}
	for _, c := range []struct{ cookie, want string }{
		{`c_user="123456789"; xs=1`, "123456789"},
		{`c_user='123456789'`, "123456789"},
		{`xs=1; c_user=%22123456789%22`, "123456789"},
		{`c_user=1234%35`, "12345"},
		{`c_user=12a4`, ""},
		{`c_user=%zz`, ""},
	} {
		if got := NewSession(LoginCookie, c.cookie, testUA, nil).UID; got != c.want {
			t.Fatalf("%q: uid %q want %q", c.cookie, got, c.want)
		}
	}
	tok := NewSession(LoginToken, "EAAGtest", testUA, nil)
	if tok.Token != "EAAGtest" || tok.Cookie != "" || tok.UID != "" {
		t.Fatalf("token session %+v", tok)
	}
}

func TestWhoAmIUser(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/me" && r.URL.Query().Get("metadata") == "1" {
			w.Write([]byte(`{"id":"100012345","name":"Ana Lee","metadata":{"type":"user"}}`))
			return
		}
		http.NotFound(w, r)
	})
	s := newTestSession(LoginToken, "EAAGtok", f.hosts())
	id, err := s.WhoAmI(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if id != (Identity{UID: "100012345", Name: "Ana Lee", IsPage: false}) {
		t.Fatalf("identity %+v", id)
	}
	if s.UID != "100012345" {
		t.Fatalf("session uid %q", s.UID)
	}
	reqs := f.requests()
	if len(reqs) != 1 {
		t.Fatalf("want 1 request, got %d", len(reqs))
	}
	r := reqs[0]
	if r.Header.Get("Authorization") != "OAuth EAAGtok" || r.Header.Get("User-Agent") != testUA {
		t.Fatalf("headers %v", r.Header)
	}
	if r.Header.Get("Cookie") != "" || strings.Contains(r.URL.RawQuery, "EAAGtok") {
		t.Fatalf("token leaked into cookie/url: %v %s", r.Header, r.URL.RawQuery)
	}
	if got := r.URL.Query().Get("fields"); got != "id,name,metadata{type}" {
		t.Fatalf("fields %q", got)
	}
}

func TestWhoAmIPage(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/me" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("metadata") == "1" {
			// Newer Graph versions drop metadata.
			w.Write([]byte(`{"id":"200098765","name":"Corner Bakery"}`))
			return
		}
		if r.URL.Query().Get("fields") == "category" {
			w.Write([]byte(`{"category":"Bakery","id":"200098765"}`))
			return
		}
		http.NotFound(w, r)
	})
	s := newTestSession(LoginToken, "EAAGpage", f.hosts())
	id, err := s.WhoAmI(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if id != (Identity{UID: "200098765", Name: "Corner Bakery", IsPage: true}) {
		t.Fatalf("identity %+v", id)
	}
	if n := len(f.requests()); n != 2 {
		t.Fatalf("want 2 requests, got %d", n)
	}
}

// modernGraph mimics a Graph version that rejects unknown fields: metadata
// is gone for everyone, and "category" exists only on Page nodes.
func modernGraph(isPage bool) func(w http.ResponseWriter, r *http.Request) {
	node, id, name := "User", "100012345", "Ana Lee"
	if isPage {
		node, id, name = "Page", "200098765", "Corner Bakery"
	}
	reject := func(w http.ResponseWriter, field string) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":{"message":"(#100) Tried accessing nonexisting field (` + field + `) on node type (` + node + `)","type":"OAuthException","code":100}}`))
	}
	return func(w http.ResponseWriter, r *http.Request) {
		fields := r.URL.Query().Get("fields")
		switch {
		case r.URL.Path != "/me":
			http.NotFound(w, r)
		case r.URL.Query().Get("metadata") == "1" || strings.Contains(fields, "metadata"):
			reject(w, "metadata")
		case strings.Contains(fields, "category") && !isPage:
			reject(w, "category")
		case fields == "category":
			w.Write([]byte(`{"category":"Bakery","id":"` + id + `"}`))
		case fields == "id,name":
			w.Write([]byte(`{"id":"` + id + `","name":"` + name + `"}`))
		default:
			http.NotFound(w, r)
		}
	}
}

func TestWhoAmIMetadataFieldRejectedPage(t *testing.T) {
	f := newFakeFB(t, modernGraph(true))
	s := newTestSession(LoginToken, "EAAGpage", f.hosts())
	id, err := s.WhoAmI(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if id != (Identity{UID: "200098765", Name: "Corner Bakery", IsPage: true}) || s.UID != "200098765" {
		t.Fatalf("identity %+v uid %q", id, s.UID)
	}
}

func TestWhoAmICategoryRejectedIsUser(t *testing.T) {
	f := newFakeFB(t, modernGraph(false))
	s := newTestSession(LoginToken, "EAAGuser", f.hosts())
	id, err := s.WhoAmI(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if id != (Identity{UID: "100012345", Name: "Ana Lee", IsPage: false}) || s.UID != "100012345" {
		t.Fatalf("identity %+v uid %q", id, s.UID)
	}
}

func TestWhoAmICategoryProbeDeadToken(t *testing.T) {
	dead := fixture(t, "dead_expired.json")
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("fields") == "category" {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(dead))
			return
		}
		w.Write([]byte(`{"id":"100055","name":"Bo Tran"}`))
	})
	s := newTestSession(LoginToken, "EAAGx", f.hosts())
	if _, err := s.WhoAmI(context.Background()); !errors.Is(err, ErrLoginDead) {
		t.Fatalf("want ErrLoginDead, got %v", err)
	}
}

func TestWhoAmIFallbackWithoutCategoryIsUser(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"id":"100055","name":"Bo Tran"}`))
	})
	s := newTestSession(LoginToken, "EAAGx", f.hosts())
	id, err := s.WhoAmI(context.Background())
	if err != nil || id.IsPage || id.UID != "100055" {
		t.Fatalf("id %+v err %v", id, err)
	}
}

func TestWhoAmIExpired(t *testing.T) {
	body := fixture(t, "dead_expired.json")
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(body))
	})
	s := newTestSession(LoginToken, "EAAGold", f.hosts())
	_, err := s.WhoAmI(context.Background())
	if !errors.Is(err, ErrLoginDead) {
		t.Fatalf("want ErrLoginDead, got %v", err)
	}
	if n := len(f.requests()); n != 1 {
		t.Fatalf("dead token must not try the fallback: %d requests", n)
	}
}

func TestWhoAmIErrorNeverEchoesToken(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":{"message":"Malformed access token EAAxyzSECRET","type":"OAuthException","code":190}}`))
	})
	s := newTestSession(LoginToken, "EAAxyzSECRET", f.hosts())
	_, err := s.WhoAmI(context.Background())
	if !errors.Is(err, ErrLoginDead) || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("got %v", err)
	}
}

func TestWhoAmIEmptyNameIsError(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"id":"1"}`))
	})
	s := newTestSession(LoginToken, "EAAGx", f.hosts())
	if _, err := s.WhoAmI(context.Background()); err == nil || errors.Is(err, ErrLoginDead) {
		t.Fatalf("want plain error, got %v", err)
	}
}

func TestWhoAmINetFailure(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {})
	h := f.hosts()
	f.srv.Close()
	s := newTestSession(LoginToken, "EAAGx", h)
	_, err := s.WhoAmI(context.Background())
	if !netx.IsNetFailure(err) || errors.Is(err, ErrLoginDead) {
		t.Fatalf("want net failure, got %v", err)
	}
}

const testCookie = "c_user=61553208874419; xs=38%3Ak"

func TestWhoAmICookie(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/help/":
			w.Write([]byte(`<form><input type="hidden" name="fb_dtsg" value="NAc-dtsg:42" /></form>`))
		case "/profile.php":
			if r.URL.Query().Get("id") != "61553208874419" {
				http.NotFound(w, r)
				return
			}
			w.Write([]byte(`<html><head><title>Mai &amp; Linh | Facebook</title></head></html>`))
		default:
			http.NotFound(w, r)
		}
	})
	s := newTestSession(LoginCookie, testCookie, f.hosts())
	id, err := s.WhoAmI(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if id != (Identity{UID: "61553208874419", Name: "Mai & Linh"}) {
		t.Fatalf("identity %+v", id)
	}
	if s.formToken != "NAc-dtsg:42" {
		t.Fatalf("form token %q", s.formToken)
	}
	for _, r := range f.requests() {
		if r.Header.Get("Cookie") != testCookie || r.Header.Get("User-Agent") != testUA || r.Header.Get("Authorization") != "" {
			t.Fatalf("headers on %s: %v", r.URL.Path, r.Header)
		}
	}
}

func TestWhoAmICookieLoginPage(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/help/":
			w.Write([]byte(`["DTSGInitialData",[],{"token":"NAc-x"}]`))
		case "/profile.php":
			http.Redirect(w, r, "/login/?next=profile", http.StatusFound)
		default:
			w.Write([]byte(`<title>Log in to Facebook</title>`))
		}
	})
	s := newTestSession(LoginCookie, testCookie, f.hosts())
	if _, err := s.WhoAmI(context.Background()); !errors.Is(err, ErrLoginDead) {
		t.Fatalf("want ErrLoginDead, got %v", err)
	}
}

func TestWhoAmICookieWithoutUID(t *testing.T) {
	s := newTestSession(LoginCookie, "xs=1; datr=2", Hosts{})
	if _, err := s.WhoAmI(context.Background()); !errors.Is(err, ErrLoginDead) {
		t.Fatalf("want ErrLoginDead, got %v", err)
	}
}

func TestLoadFormTokenFallbackOrder(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/help/", "/":
			w.Write([]byte(`<html>nothing here</html>`))
		case "/v2.3/dialog/oauth":
			w.Write([]byte(`require("DTSGInitialData",[],{"token":"NAc-oauth"},258)`))
		default:
			http.NotFound(w, r)
		}
	})
	s := newTestSession(LoginCookie, testCookie, f.hosts())
	tok, err := s.loadFormToken(context.Background())
	if err != nil || tok != "NAc-oauth" {
		t.Fatalf("tok %q err %v", tok, err)
	}
	var paths []string
	for _, r := range f.requests() {
		paths = append(paths, r.URL.Path)
	}
	if strings.Join(paths, " ") != "/help/ / /v2.3/dialog/oauth" {
		t.Fatalf("order %v", paths)
	}
	// Cached: no more requests.
	if tok2, err := s.loadFormToken(context.Background()); err != nil || tok2 != tok || len(f.requests()) != 3 {
		t.Fatalf("cache miss: %q %v %d", tok2, err, len(f.requests()))
	}
}

func TestLoadFormTokenWWWStep(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			w.Write([]byte(`["DTSGInitialData",[],{"token":"NAc-www"}]`))
			return
		}
		w.Write([]byte(`nothing`))
	})
	s := newTestSession(LoginCookie, testCookie, f.hosts())
	if tok, err := s.loadFormToken(context.Background()); err != nil || tok != "NAc-www" {
		t.Fatalf("tok %q err %v", tok, err)
	}
}

func TestLoadFormTokenDeadAfterThree(t *testing.T) {
	var ok atomic.Bool
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		if ok.Load() && r.URL.Path == "/help/" {
			w.Write([]byte(`<input name="fb_dtsg" value="NAc-ok" />`))
			return
		}
		w.Write([]byte(`nothing`))
	})
	s := newTestSession(LoginCookie, testCookie, f.hosts())
	ctx := context.Background()
	for i := 1; i <= 2; i++ {
		if _, err := s.loadFormToken(ctx); err == nil || errors.Is(err, ErrLoginDead) {
			t.Fatalf("attempt %d: want plain error, got %v", i, err)
		}
	}
	// A success in between resets the streak.
	ok.Store(true)
	if _, err := s.loadFormToken(ctx); err != nil {
		t.Fatal(err)
	}
	ok.Store(false)
	s.formToken = ""
	for i := 1; i <= 2; i++ {
		if _, err := s.loadFormToken(ctx); err == nil || errors.Is(err, ErrLoginDead) {
			t.Fatalf("after reset attempt %d: got %v", i, err)
		}
	}
	if _, err := s.loadFormToken(ctx); !errors.Is(err, ErrLoginDead) {
		t.Fatalf("third failure: want ErrLoginDead, got %v", err)
	}
}

func TestLoadFormTokenNetFailureNotCounted(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {})
	h := f.hosts()
	f.srv.Close()
	s := newTestSession(LoginCookie, testCookie, h)
	for i := 0; i < 5; i++ {
		_, err := s.loadFormToken(context.Background())
		if !netx.IsNetFailure(err) || errors.Is(err, ErrLoginDead) {
			t.Fatalf("attempt %d: want net failure, got %v", i, err)
		}
	}
	if s.formFails != 0 {
		t.Fatalf("net failures counted: %d", s.formFails)
	}
}

// A token stuck at a checkpoint (190 with subcode 490 or 459) must say so,
// so the engine can show Checkpoint instead of Token expired.
func TestWhoAmICheckpointNote(t *testing.T) {
	cases := []struct {
		name, body string
		want       bool
	}{
		{"490", fixture(t, "dead_checkpoint.json"), true},
		{"459", `{"error":{"message":"Error validating access token: You cannot access the app till you log in to www.facebook.com and follow the instructions given.","type":"OAuthException","code":190,"error_subcode":459}}`, true},
		{"expired", fixture(t, "dead_expired.json"), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				w.Write([]byte(c.body))
			})
			s := newTestSession(LoginToken, "EAAGold", f.hosts())
			_, err := s.WhoAmI(context.Background())
			if !errors.Is(err, ErrLoginDead) {
				t.Fatalf("want ErrLoginDead, got %v", err)
			}
			if got := strings.Contains(strings.ToLower(err.Error()), "checkpoint"); got != c.want {
				t.Fatalf("checkpoint in %q = %v, want %v", err, got, c.want)
			}
		})
	}
}

func TestPerformCheckpointNote(t *testing.T) {
	body := fixture(t, "dead_checkpoint.json")
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(body))
	})
	s := newTestSession(LoginToken, "EAAGold", f.hosts())
	res := s.Perform(context.Background(), "follow", "100012345678901", "")
	if res.Outcome != LoginDead || !strings.Contains(strings.ToLower(res.Note), "checkpoint") {
		t.Fatalf("got %v %q", res.Outcome, res.Note)
	}
}

// The automation notice (190/459) seen during the login check is dismissed
// once, as for actions; if that works the check goes on normally.
func TestWhoAmIClearsAutomationNotice(t *testing.T) {
	var cleared atomic.Bool
	notice := `{"error":{"message":"Error validating access token: You cannot access the app till you log in to www.facebook.com and follow the instructions given.","type":"OAuthException","code":190,"error_subcode":459}}`
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/graphql":
			cleared.Store(true)
			w.Write([]byte(`{"data":{},"success":true}`))
		case !cleared.Load():
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(notice))
		case r.URL.Path == "/me":
			w.Write([]byte(`{"id":"100012345","name":"Ana Lee","metadata":{"type":"user"}}`))
		default:
			http.NotFound(w, r)
		}
	})
	s := newTestSession(LoginToken, "EAAGtok", f.hosts())
	id, err := s.WhoAmI(context.Background())
	if err != nil || id.UID != "100012345" {
		t.Fatalf("got %+v, %v", id, err)
	}
}

// A token taken from a browser session is refused by Graph without that
// session's cookie: a token session with a cookie sends both, on the login
// check and on actions. Without one it sends no Cookie header.
func TestTokenSessionSendsCookie(t *testing.T) {
	const cookie = "c_user=100012345; xs=38%3Ak"
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/me" {
			w.Write([]byte(`{"id":"100012345","name":"Ana Lee","metadata":{"type":"user"}}`))
			return
		}
		w.Write([]byte(`{"success":true}`))
	})
	s := newTestSession(LoginToken, "EAAGtok", f.hosts()).WithCookie(" " + cookie + " ")
	if s.Cookie != cookie || s.Token != "EAAGtok" {
		t.Fatalf("session %q %q", s.Token, s.Cookie)
	}
	if _, err := s.WhoAmI(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.Perform(context.Background(), "like", "100012345_1", "")
	reqs := f.requests()
	if len(reqs) < 2 {
		t.Fatalf("requests %d", len(reqs))
	}
	for _, r := range reqs {
		if r.Header.Get("Authorization") != "OAuth EAAGtok" || r.Header.Get("Cookie") != cookie {
			t.Errorf("%s %s: auth %q cookie %q", r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Cookie"))
		}
	}

	bare := newTestSession(LoginToken, "EAAGtok", f.hosts())
	if _, err := bare.WhoAmI(context.Background()); err != nil {
		t.Fatal(err)
	}
	if last := f.requests()[len(f.requests())-1]; last.Header.Get("Cookie") != "" {
		t.Errorf("token session without a cookie sent %q", last.Header.Get("Cookie"))
	}
	// A cookie login keeps its own cookie.
	ck := NewSession(LoginCookie, cookie, testUA, nil).WithCookie("c_user=1; xs=2")
	if ck.Cookie != cookie {
		t.Errorf("cookie login cookie replaced: %q", ck.Cookie)
	}
	if CookieUID(cookie) != "100012345" || CookieUID("xs=1") != "" {
		t.Error("CookieUID")
	}
}
