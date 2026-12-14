package vault

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"like4likes-tool/internal/fb"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func TestDefaults(t *testing.T) {
	s := open(t)
	got, err := s.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	want := Settings{Theme: "dark", Parallel: 5, DelayMinSec: 8, DelayMaxSec: 15, DailyCap: 60,
		Kinds:         []string{"follow", "like_page", "like", "love", "care", "haha", "wow", "sad", "angry"},
		ProxyFallback: "direct"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("defaults = %+v", got)
	}
	accs, err := s.LoadAccounts()
	if err != nil || len(accs) != 0 {
		t.Fatalf("accounts = %v, %v", accs, err)
	}
}

func TestRoundTrip(t *testing.T) {
	s := open(t)
	set := DefaultSettings()
	set.APIToken = "secret-token-123"
	set.Parallel = 9
	if err := s.SaveSettings(set); err != nil {
		t.Fatal(err)
	}
	gs, _ := s.LoadSettings()
	if !reflect.DeepEqual(gs, set) {
		t.Fatalf("settings = %+v", gs)
	}
	cap5 := 5
	accs := []Account{{UID: "100001", Name: "A", Login: fb.LoginCookie, Secret: "c_user=1; xs=2", IsPage: true,
		Enabled: true, Kinds: []string{"like"}, DailyCap: &cap5, State: "ok",
		AddedAt: time.Unix(1700000000, 0).UTC()}, {UID: "100002", Login: fb.LoginToken, Secret: "EAAB"}}
	if err := s.SaveAccounts(accs); err != nil {
		t.Fatal(err)
	}
	ga, err := s.LoadAccounts()
	if err != nil || !reflect.DeepEqual(ga, accs) {
		t.Fatalf("accounts = %+v, %v", ga, err)
	}
	// Survives reopen.
	s2, _ := Open(s.dir)
	defer s2.Close()
	if g, _ := s2.LoadSettings(); g.Parallel != 9 {
		t.Fatal("not persisted")
	}
}

func TestAtomicWriteSurvivesCrash(t *testing.T) {
	s := open(t)
	set := DefaultSettings()
	set.Parallel = 7
	if err := s.SaveSettings(set); err != nil {
		t.Fatal(err)
	}
	// A crash mid-write leaves a half-written temp file next to the good one.
	if err := os.WriteFile(filepath.Join(s.dir, "settings.json.tmp"), []byte(`{"parallel": 99,`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadSettings()
	if err != nil || got.Parallel != 7 {
		t.Fatalf("got %+v, %v", got, err)
	}
	// And the next save still works over the stale temp.
	set.Parallel = 8
	if err := s.SaveSettings(set); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.LoadSettings(); got.Parallel != 8 {
		t.Fatal("save after crash failed")
	}
}

func TestCorruptFileRecovered(t *testing.T) {
	s := open(t)
	for _, name := range []string{"settings.json", "accounts.json"} {
		if err := os.WriteFile(filepath.Join(s.dir, name), []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.LoadSettings()
	if err != nil || !reflect.DeepEqual(got, DefaultSettings()) {
		t.Fatalf("settings = %+v, %v", got, err)
	}
	accs, err := s.LoadAccounts()
	if err != nil || len(accs) != 0 {
		t.Fatalf("accounts = %v, %v", accs, err)
	}
	for _, name := range []string{"settings.json", "accounts.json"} {
		m, _ := filepath.Glob(filepath.Join(s.dir, name+".broken-*"))
		if len(m) != 1 {
			t.Fatalf("%s: broken copy missing: %v", name, m)
		}
		if _, err := os.Stat(filepath.Join(s.dir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s should have been moved away", name)
		}
	}
}

func TestStatsByHour(t *testing.T) {
	s := open(t)
	at := func(h int) { s.now = func() time.Time { return time.Date(2026, 12, 13, h, 30, 0, 0, time.Local) } }
	day := "2026-12-13"
	at(9)
	must(t, s.AddEarning(day, "u1", 0.0050, "done"))
	must(t, s.AddEarning(day, "u1", 0.0025, "done"))
	at(14)
	must(t, s.AddEarning(day, "u2", 0.0100, "done"))
	must(t, s.AddEarning(day, "u2", 0, "failed"))
	must(t, s.AddEarning(day, "u2", 0, "skipped"))
	st, err := s.DayStats(day)
	if err != nil {
		t.Fatal(err)
	}
	if st.Done != 3 || st.Failed != 1 || st.Skipped != 1 {
		t.Fatalf("counts %+v", st)
	}
	if !near(st.Total, 0.0175) || !near(st.ByHour[9], 0.0075) || !near(st.ByHour[14], 0.01) || st.ByHour[0] != 0 {
		t.Fatalf("totals %+v", st)
	}
	if !near(st.ByUID["u1"], 0.0075) || st.JobsByUID["u1"] != 2 || st.JobsByUID["u2"] != 1 {
		t.Fatalf("by uid %+v", st)
	}
	if err := s.AddEarning(day, "u", 1, "bogus"); err == nil {
		t.Fatal("bad outcome accepted")
	}
	empty, err := s.DayStats("2020-01-01")
	if err != nil || empty.Total != 0 || empty.ByUID == nil {
		t.Fatalf("empty day %+v %v", empty, err)
	}
}

func TestMask(t *testing.T) {
	for in, want := range map[string]string{"": "", "abc": "a…", "abcdef": "a…", "abcdefg": "abcdef…", "EAABwzLixnjYBO123": "EAABwz…"} {
		if got := Mask(in); got != want {
			t.Errorf("Mask(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoggerAndPrune(t *testing.T) {
	dir := t.TempDir()
	logs := filepath.Join(dir, "logs")
	_ = os.MkdirAll(logs, 0o755)
	old := filepath.Join(logs, "2020-01-01.log")
	fresh := filepath.Join(logs, "keep.log")
	_ = os.WriteFile(old, []byte("x"), 0o600)
	_ = os.WriteFile(fresh, []byte("x"), 0o600)
	_ = os.Chtimes(old, time.Now().AddDate(0, 0, -8), time.Now().AddDate(0, 0, -8))
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Logger().Info("hello", "k", "v")
	s.Close()
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("old log not pruned")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal("fresh log removed")
	}
	b, err := os.ReadFile(filepath.Join(logs, time.Now().Format("2006-01-02")+".log"))
	if err != nil || !strings.Contains(string(b), "hello") {
		t.Fatalf("log file: %q %v", b, err)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func near(a, b float64) bool { d := a - b; return d < 1e-9 && d > -1e-9 }

func TestHoldsRoundTrip(t *testing.T) {
	s := open(t)
	h, err := s.LoadHolds()
	if err != nil || h.Blocks == nil || h.Pauses == nil || len(h.Blocks)+len(h.Pauses) != 0 {
		t.Fatalf("empty holds = %+v, %v", h, err)
	}
	until := time.Date(2026, 12, 13, 16, 0, 0, 0, time.UTC)
	h.Blocks["1001"] = map[string]time.Time{"love": until}
	h.Pauses["1002"] = Pause{Until: until, Note: "Paused"}
	if err := s.SaveHolds(h); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadHolds()
	if err != nil || !got.Blocks["1001"]["love"].Equal(until) || !got.Pauses["1002"].Until.Equal(until) || got.Pauses["1002"].Note != "Paused" {
		t.Fatalf("holds = %+v, %v", got, err)
	}
	// A corrupt file reads as no holds.
	if err := os.WriteFile(filepath.Join(s.dir, "holds.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := s.LoadHolds(); err != nil || len(got.Blocks)+len(got.Pauses) != 0 {
		t.Fatalf("corrupt holds = %+v, %v", got, err)
	}
}

func TestManifestRoundTrip(t *testing.T) {
	s := open(t)
	if m, err := s.LoadManifest(); err != nil || m != nil {
		t.Fatalf("empty store: %v %v", m, err)
	}
	in := []byte(`{"version":"0.1.2","generations":[{"name":"like4likes_2","from":"0.1.2"}]}`)
	if err := s.SaveManifest(in); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadManifest()
	var c bytes.Buffer
	if err == nil {
		err = json.Compact(&c, got)
	}
	if err != nil || c.String() != string(in) {
		t.Fatalf("got %q %v", got, err)
	}
}

func TestResumeRoundTripAndClear(t *testing.T) {
	s := open(t)
	if _, found, err := s.LoadResume(); err != nil || found {
		t.Fatalf("empty store: found=%v err=%v", found, err)
	}
	at := time.Date(2026, 12, 14, 9, 30, 0, 0, time.UTC)
	in := Resume{UIDs: []string{"1001", "1002"}, FromVersion: "0.1.1", ToVersion: "0.1.2", SavedAt: at, Tries: 1}
	if err := s.SaveResume(in); err != nil {
		t.Fatal(err)
	}
	got, found, err := s.LoadResume()
	if err != nil || !found || !reflect.DeepEqual(got, in) {
		t.Fatalf("got %+v found=%v err=%v", got, found, err)
	}
	if err := s.ClearResume(); err != nil {
		t.Fatal(err)
	}
	if _, found, err := s.LoadResume(); err != nil || found {
		t.Fatalf("after clear: found=%v err=%v", found, err)
	}
	if err := s.ClearResume(); err != nil { // nothing to clear is fine
		t.Fatalf("second clear: %v", err)
	}
	// A corrupt record is set aside and reads as none.
	if err := os.WriteFile(filepath.Join(s.dir, "resume.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, found, err := s.LoadResume(); err != nil || found {
		t.Fatalf("corrupt: found=%v err=%v", found, err)
	}
}
