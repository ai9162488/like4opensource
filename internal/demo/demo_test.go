package demo

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"like4likes-tool/internal/fb"
	"like4likes-tool/internal/l4l"
	"like4likes-tool/internal/netx"
	"like4likes-tool/internal/vault"
)

func TestEnabledOnlyWithOne(t *testing.T) {
	for v, want := range map[string]bool{"": false, "0": false, "true": false, "1": true} {
		t.Setenv(EnvVar, v)
		if got := Enabled(); got != want {
			t.Errorf("%s=%q: Enabled() = %v, want %v", EnvVar, v, got, want)
		}
	}
}

func TestSeedWritesEveryState(t *testing.T) {
	dir := t.TempDir()
	store, err := vault.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	d := New()
	if err := d.Seed(store, dir); err != nil {
		t.Fatal(err)
	}
	accs, err := store.LoadAccounts()
	if err != nil || len(accs) != 24 {
		t.Fatalf("accounts = %d, %v; want 24", len(accs), err)
	}
	states := map[string]bool{}
	for _, a := range accs {
		states[a.State] = true
		if strings.HasPrefix(a.Secret, "EAA") || strings.Contains(a.Secret, "c_user") {
			t.Errorf("%s: secret looks like a real login", a.UID)
		}
	}
	for _, s := range []string{stReady, stPending, stNotAccepted, stTokenExpired, stCookieExpired, stCheckpoint, stProxyFailed} {
		if !states[s] {
			t.Errorf("no account in state %q", s)
		}
	}
	set, _ := store.LoadSettings()
	if set.APIToken == "" {
		t.Error("settings have no API token, the demo would open on the connect screen")
	}
}

func TestEarnedOverride(t *testing.T) {
	at := time.Date(2026, 12, 14, 15, 0, 0, 0, time.Local) // all nine chart hours fall today
	day := func(env string) vault.DayStats {
		t.Helper()
		t.Setenv(EnvEarned, env)
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "stats"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := writeDay(dir, at); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dir, "stats", at.Format("2006-01-02")+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var ds vault.DayStats
		if err := json.Unmarshal(b, &ds); err != nil {
			t.Fatal(err)
		}
		return ds
	}
	ds := day("12345.6789")
	if math.Abs(ds.Total-12345.6789) > 1e-6 || ds.ByUID[seeds[0].uid] != 12345.6789 {
		t.Errorf("override: total %v, first account %v", ds.Total, ds.ByUID[seeds[0].uid])
	}
	for _, bad := range []string{"", "abc", "-5", "0", "NaN", "Inf", "1e12"} {
		ds = day(bad)
		if math.Abs(ds.Total-seedTotal) > 1e-9 || ds.ByUID[seeds[0].uid] != seeds[0].earned {
			t.Errorf("%q: total %v, first account %v; want the seeded numbers", bad, ds.Total, ds.ByUID[seeds[0].uid])
		}
	}
}

func TestBackEnds(t *testing.T) {
	d := New()
	ctx := context.Background()
	api := d.API()

	// Under review ⇒ WAIT with the review reason.
	_, err := api.FetchTasks(ctx, "100094770123981", []string{"follow"}, 1)
	var ae *l4l.APIError
	if !errors.As(err, &ae) || ae.Code != l4l.CodeWait {
		t.Fatalf("pending account: err = %v, want WAIT", err)
	}
	// Nothing to do ⇒ EMPTY.
	if _, err := api.FetchTasks(ctx, "61553208874419", []string{"follow"}, 1); !errors.As(err, &ae) || ae.Code != l4l.CodeEmpty {
		t.Fatalf("empty account: err = %v, want EMPTY", err)
	}

	// Expired logins are refused until replaced; the bad proxy never answers.
	if _, err := d.identity(secretOf(4, seeds[4]), netx.ProxySpec{}); !errors.Is(err, fb.ErrLoginDead) {
		t.Errorf("expired login: err = %v", err)
	}
	if _, err := d.identity("a new login", netx.ProxySpec{}); err != nil {
		t.Errorf("new login: err = %v", err)
	}
	bad, _ := netx.ParseProxy(badProxy)
	if _, err := d.identity(secretOf(5, seeds[5]), bad); !netx.IsNetFailure(err) {
		t.Errorf("bad proxy: err = %v, want a network failure", err)
	}
	if _, err := d.Probe(ctx, bad); err == nil {
		t.Error("probe of the bad proxy worked")
	}
	good, _ := netx.ParseProxy("177.54.30.21:8080:marco:k29x")
	if r, err := d.Probe(ctx, good); err != nil || r.Country != "BR" {
		t.Errorf("probe = %+v, %v", r, err)
	}

	// A successful report adds the reward to the balance.
	var tasks []l4l.Task
	for i := 0; i < 50 && len(tasks) == 0; i++ {
		tasks, _ = api.FetchTasks(ctx, "100089441207733", []string{"follow"}, 1)
	}
	if len(tasks) != 1 {
		t.Fatal("no task handed out")
	}
	before, _ := api.Me(ctx)
	if err := api.ReportTask(ctx, tasks[0].JobID, true, false); err != nil {
		t.Fatal(err)
	}
	after, _ := api.Me(ctx)
	if got := after.Balance - before.Balance; got < 0.0059 || got > 0.0061 {
		t.Errorf("balance grew by %.4f, want 0.0060", got)
	}
}

func TestDirKeepsRecentFolders(t *testing.T) {
	t.Setenv("TMP", t.TempDir())
	t.Setenv("TEMP", os.Getenv("TMP"))
	t.Setenv("TMPDIR", os.Getenv("TMP"))
	busy, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	stale, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	fresh, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	for d, want := range map[string]bool{busy: true, stale: false, fresh: true} {
		if _, err := os.Stat(d); (err == nil) != want {
			t.Errorf("%s exists = %v, want %v", filepath.Base(d), err == nil, want)
		}
	}
}

func TestPastedLoginsGetStableAccounts(t *testing.T) {
	d := New()
	ctx := context.Background()
	tok := "EAAG" + strings.Repeat("x", 30)
	a, err := d.WhoAmI(ctx, fb.LoginToken, tok, "", "Mozilla/5.0 Chrome", netx.ProxySpec{})
	b, _ := d.WhoAmI(ctx, fb.LoginToken, tok, "", "Mozilla/5.0 Edge", netx.ProxySpec{})
	if err != nil || a != b || a.Name == "" || len(a.UID) != 15 || !strings.HasPrefix(a.UID, "1000") {
		t.Errorf("pasted token = %+v / %+v, %v", a, b, err)
	}
	if c, _ := d.WhoAmI(ctx, fb.LoginToken, tok+"y", "", "x", netx.ProxySpec{}); c.UID == a.UID {
		t.Errorf("two tokens share id %s", c.UID)
	}
	ck, _ := d.WhoAmI(ctx, fb.LoginCookie, "c_user=61553208874419;xs=38%3Ak", "", "x", netx.ProxySpec{})
	if ck.UID != "61553208874419" || ck.Name == "" {
		t.Errorf("pasted cookie = %+v", ck)
	}
	// Fixing a seeded account: any pasted login works and keeps its id.
	if f, err := d.WhoAmI(ctx, fb.LoginToken, tok, "", seedUA, netx.ProxySpec{}); err != nil || f.UID != "" {
		t.Errorf("fix of a seeded account = %+v, %v", f, err)
	}
	// Seeded logins still answer as seeded (and expired ones are refused).
	if s, _ := d.WhoAmI(ctx, fb.LoginToken, secretOf(0, seeds[0]), "", "x", netx.ProxySpec{}); s.UID != seeds[0].uid {
		t.Errorf("seeded login = %+v", s)
	}
	if _, err := d.WhoAmI(ctx, fb.LoginToken, secretOf(4, seeds[4]), "", "x", netx.ProxySpec{}); !errors.Is(err, fb.ErrLoginDead) {
		t.Errorf("expired seeded login: %v", err)
	}
}

func TestMeRefusesBadTokens(t *testing.T) {
	d := New()
	for _, tok := range []string{"", "short", "1234567", "my-BAD-token-123", "Wrong-token-1234", "xxwrongxx"} {
		_, err := d.APIFor(tok).Me(context.Background())
		var ae *l4l.APIError
		if !errors.As(err, &ae) || ae.Code != l4l.CodeDenied || ae.HTTP != 401 {
			t.Errorf("token %q: err = %v, want DENIED 401", tok, err)
		}
	}
	for _, tok := range []string{"12345678", "abcdef-token-123"} {
		if _, err := d.APIFor(tok).Me(context.Background()); err != nil {
			t.Errorf("token %q refused: %v", tok, err)
		}
	}
}
