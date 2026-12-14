package demo

import (
	"context"
	"errors"
	"os"
	"time"

	"like4likes-tool/internal/l4l"
	"like4likes-tool/internal/selfupdate"
)

// EnvUpdate shows the update strips in the demo (with L4L_DEMO=1):
//
//	normal     0.1.2 is offered ("Version 0.1.2 is available"); Update now
//	           downloads it while the accounts run (holding at 62% for a
//	           while), stops them, and stays on "Installing…".
//	mandatory  the same offer, then MandatoryAfter after the first job
//	           request (Run all) the release becomes mandatory: like4likes answers UPDATE_REQUIRED,
//	           two accounts take ~30 s to finish their jobs (finishing), the
//	           first download holds at 62% then fails (retry in 1 min), Try
//	           again fails once more (retry in 2 min), the next Try again
//	           installs and stays on "Installing…".
//
// Nothing is downloaded or installed and the tool never quits by itself.
const EnvUpdate = "L4L_DEMO_UPDATE"

// UpdateFrom is the version the demo tool reports when EnvUpdate is set.
const UpdateFrom = "0.1.1"

const (
	updateTo   = "0.1.2"
	updateSize = 10905190 // 10.4 MB
	// MandatoryAfter: time from the first job request to the mandatory release.
	MandatoryAfter = 40 * time.Second
)

// UpdateMode is "normal", "mandatory", or "" (no update shown).
func UpdateMode() string {
	switch v := os.Getenv(EnvUpdate); v {
	case "normal", "mandatory":
		return v
	}
	return ""
}

// updateDemo is the state of the fake update (only with EnvUpdate).
type updateDemo struct {
	mode string
	// timings (shortened by tests)
	after, hold, ramp, stall time.Duration

	firstJob time.Time
	flipped  bool
	flip     chan struct{}   // closed when the release turns mandatory
	held     map[string]bool // jobs in hand that wait for the flip, then take hold longer
	// prefer: the accounts whose jobs are held first (the top rows of the
	// mockup); after grace any account's job is.
	prefer    map[string]bool
	grace     time.Duration
	downloads int
}

// EnableUpdate turns on the fake update for mode ("normal" or "mandatory").
func (d *Demo) EnableUpdate(mode string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.upd = &updateDemo{mode: mode, after: MandatoryAfter, hold: 30 * time.Second, ramp: 4 * time.Second,
		stall: 25 * time.Second, flip: make(chan struct{}), held: map[string]bool{},
		prefer: map[string]bool{seeds[0].uid: true, seeds[1].uid: true}, grace: time.Minute}
}

// mandatoryLocked: the release is mandatory now (d.mu held).
func (d *Demo) mandatoryLocked() bool { return d.upd != nil && d.upd.flipped }

// Manifest is the fake release manifest (/tool/latest.json).
func (d *Demo) Manifest(context.Context) (*selfupdate.Release, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	rel := &selfupdate.Release{
		Version: updateTo,
		URL:     "https://web.like4likes.com/download/Like4LikesTool-" + updateTo + "-setup.exe",
		SHA256:  "5f1c0e9a7b3d2c4e6f8a9b0c1d2e3f4a5b6c7d8e9f0a1b2c3d4e5f6a7b8c9d0e",
		Notes:   "Updates install by themselves when like4likes requires them.\nAccounts that were running start again after an update.\nFaster account checks.",
	}
	if d.mandatoryLocked() {
		rel.MinVersion = updateTo
		rel.Generations = []selfupdate.Generation{{Name: "like4likes_2", From: updateTo}}
	}
	return rel, nil
}

// fetchRefused is the UPDATE_REQUIRED answer once the release is
// mandatory; it also notes the first job request.
func (d *Demo) fetchRefused() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.mandatoryLocked() {
		return &l4l.APIError{Code: l4l.CodeUpdateRequired, HTTP: 426} // sent the current generation
	}
	if d.upd != nil && d.upd.firstJob.IsZero() {
		d.upd.firstJob = time.Now()
	}
	return nil
}

// performStart notes a job being performed. In the mandatory demo, from
// MandatoryAfter after the first job request, the jobs of the preferred
// accounts (any account after grace) are held: they wait until the release
// turns mandatory, which happens once two are held, so the update finishes
// exactly two tasks.
func (d *Demo) performStart(uid string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	u := d.upd
	if u == nil || u.mode != "mandatory" || u.flipped || u.firstJob.IsZero() {
		return
	}
	since := time.Since(u.firstJob)
	if since < u.after || (!u.prefer[uid] && since < u.after+u.grace) {
		return
	}
	u.held[uid] = true
	if len(u.held) >= 2 {
		u.flipped = true
		close(u.flip)
	}
}

// performHold makes a held job wait for the mandatory release, then take
// hold longer (nothing for other jobs). It ends early with ctx.
func (d *Demo) performHold(ctx context.Context, uid string) error {
	d.mu.Lock()
	u := d.upd
	held := u != nil && u.held[uid]
	d.mu.Unlock()
	if !held {
		return nil
	}
	select {
	case <-u.flip:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-time.After(u.hold):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// performDone ends a job.
func (d *Demo) performDone(uid string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.upd != nil {
		delete(d.upd.held, uid)
	}
}

var errDemoDownload = errors.New("demo: the connection was reset")

// DownloadUpdate fakes the installer download (see EnvUpdate).
func (d *Demo) DownloadUpdate(ctx context.Context, _ *selfupdate.Release, progress func(done, total int64)) (string, error) {
	d.mu.Lock()
	u := d.upd
	n := 0
	if u != nil {
		n = u.downloads
		u.downloads++
	}
	d.mu.Unlock()
	if u == nil {
		return "", errors.New("demo: no update")
	}
	ramp := func(from, to int) error {
		const steps = 40
		for i := 1; i <= steps; i++ {
			select {
			case <-time.After(u.ramp / steps):
			case <-ctx.Done():
				return ctx.Err()
			}
			p := from + (to-from)*i/steps
			progress((int64(updateSize)*int64(p)+99)/100, updateSize) // rounded up: the app shows p%
		}
		return nil
	}
	stall := func() error {
		select {
		case <-time.After(u.stall):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	steps := []func() error{func() error { return ramp(0, 62) }, stall}
	var fail error
	switch {
	case u.mode == "mandatory" && n == 0:
		fail = errDemoDownload
	case u.mode == "mandatory" && n == 1:
		steps, fail = []func() error{func() error { return ramp(0, 15) }}, errDemoDownload
	case u.mode == "mandatory":
		steps = []func() error{func() error { return ramp(0, 100) }}
	default:
		steps = append(steps, func() error { return ramp(62, 100) })
	}
	for _, s := range steps {
		if err := s(); err != nil {
			return "", err
		}
	}
	if fail != nil {
		return "", fail
	}
	return "Like4LikesTool-" + updateTo + "-setup.exe", nil
}

// RunInstaller never installs: the demo stays on "Installing…" until the
// window is closed.
func (d *Demo) RunInstaller(path, dir string) error {
	select {}
}

// InstallDir is a folder the fake installer would use.
func (d *Demo) InstallDir() (string, error) { return os.TempDir(), nil }
