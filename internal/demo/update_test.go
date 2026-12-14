package demo

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"like4likes-tool/internal/l4l"
	"like4likes-tool/internal/selfupdate"
)

func TestUpdateModeEnv(t *testing.T) {
	for v, want := range map[string]string{"": "", "1": "", "normal": "normal", "mandatory": "mandatory", "Mandatory": ""} {
		t.Setenv(EnvUpdate, v)
		if got := UpdateMode(); got != want {
			t.Errorf("%s=%q: %q, want %q", EnvUpdate, v, got, want)
		}
	}
}

func fastUpdate(d *Demo, mode string) {
	d.EnableUpdate(mode)
	d.mu.Lock()
	d.upd.after, d.upd.hold, d.upd.ramp, d.upd.stall, d.upd.grace = 0, 30*time.Millisecond, 4*time.Millisecond, 5*time.Millisecond, time.Hour
	d.mu.Unlock()
}

// Mandatory demo: offered first; after the first job request the jobs of
// the two preferred accounts are held until both are in hand, then the
// release is mandatory and fetching is refused with UPDATE_REQUIRED (sent
// with the current generation, so the app's re-check enters update mode).
func TestMandatoryDemoFlips(t *testing.T) {
	d := New()
	fastUpdate(d, "mandatory")
	ctx := context.Background()
	rel, _ := d.Manifest(ctx)
	if !selfupdate.ValidVersion(rel.Version) || selfupdate.Mandatory(rel, UpdateFrom) || selfupdate.Newer(rel, UpdateFrom) == nil {
		t.Fatalf("offer %+v", rel)
	}
	if _, err := d.API().FetchTasks(ctx, seeds[0].uid, []string{"follow"}, 1); err != nil {
		var ae *l4l.APIError
		if !errors.As(err, &ae) || ae.Code == l4l.CodeUpdateRequired {
			t.Fatalf("fetch before the flip: %v", err)
		}
	}
	if d.performStart("x"); d.mandatoryLocked() || d.performHold(ctx, "x") != nil {
		t.Fatal("a job of an account not preferred was held before grace")
	}
	a, b := seeds[0].uid, seeds[1].uid
	d.performStart(a)
	if d.mandatoryLocked() {
		t.Fatal("mandatory with one job in hand")
	}
	held := make(chan error, 1)
	go func() { held <- d.performHold(ctx, a) }() // waits for the flip
	select {
	case <-held:
		t.Fatal("held job ended before the flip")
	case <-time.After(20 * time.Millisecond):
	}
	d.performStart(b)
	if err := <-held; err != nil {
		t.Fatal(err)
	}
	rel, _ = d.Manifest(ctx)
	if !selfupdate.Mandatory(rel, UpdateFrom) || selfupdate.GenerationFor(rel, UpdateFrom) == selfupdate.GenerationFor(rel, updateTo) {
		t.Fatalf("not mandatory after the flip: %+v", rel)
	}
	_, err := d.API().FetchTasks(ctx, seeds[2].uid, []string{"follow"}, 1)
	var ae *l4l.APIError
	if !errors.As(err, &ae) || ae.Code != l4l.CodeUpdateRequired || ae.Generation != "" {
		t.Fatalf("fetch after the flip: %v", err)
	}
}

// Downloads: mandatory fails twice (62 %, then early) then succeeds;
// normal succeeds at once. The size is reported.
func TestDemoDownloads(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want []string // per try: "ok"/"fail" @ last percent
	}{
		{"mandatory", []string{"fail@62", "fail@15", "ok@100"}},
		{"normal", []string{"ok@100"}},
	} {
		d := New()
		fastUpdate(d, tc.mode)
		for i, w := range tc.want {
			last := 0
			_, err := d.DownloadUpdate(context.Background(), nil, func(done, total int64) {
				if total != updateSize {
					t.Fatalf("total %d", total)
				}
				last = int(done * 100 / total)
			})
			got := "ok"
			if err != nil {
				got = "fail"
			}
			if got += "@" + strconv.Itoa(last); got != w {
				t.Errorf("%s try %d: %s, want %s", tc.mode, i, got, w)
			}
		}
	}
}
