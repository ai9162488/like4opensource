package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"like4likes-tool/internal/selfupdate"
	"like4likes-tool/internal/vault"
)

// Updates. A normal release is offered ("update" event, the farmer presses
// Update now: InstallUpdate). A mandatory one (min_version above this tool,
// seen at startup, in the 30-minute check, or like4likes answering
// UPDATE_REQUIRED) installs itself: no new jobs, the jobs in hand are
// finished and reported, then download (retried 1, 2, 5, 10 min, then every
// 10 min), installer, quit. Both ways save the accounts that were running;
// the next start runs them again once. Settings, today's totals, daily
// limits used and paused accounts are on disk already and are not touched.

// eventUpdateState carries the update under way (UpdateState), or null when
// an "Update now" ended without installing.
const eventUpdateState = "updateState"

// Update phases (UpdateState.Phase).
const (
	phaseFinishing   = "finishing"   // jobs in hand are finished and reported
	phaseDownloading = "downloading" // Percent of the installer received
	phaseInstalling  = "installing"  // the installer runs, the tool reopens
	phaseRetrying    = "retrying"    // the download failed, next try in RetryInSec
)

// updateDrainWait bounds the wait for jobs in hand: a job is reported at
// the latest 10 minutes after it was handed out, plus a margin. After it
// the update goes on anyway.
const updateDrainWait = 11 * time.Minute

// UpdateState is the payload of the updateState event and State().UpdateState.
type UpdateState struct {
	Phase   string `json:"phase"`
	Version string `json:"version"`
	// Mandatory: the automatic update (false: the farmer pressed Update now).
	Mandatory bool `json:"mandatory"`
	// InFlight: accounts still finishing a job (phase finishing).
	InFlight int `json:"inFlight"`
	// Percent of the download (phase downloading; 0 when the size is unknown).
	Percent int `json:"percent"`
	// RetryInSec: seconds to the next download try (phase retrying).
	RetryInSec int `json:"retryInSec"`
}

// updateFlow is the update under way. A mandatory one ends only when the
// app quits.
type updateFlow struct {
	mandatory bool
	// locked: Run all, Start and Add accounts are refused.
	locked bool
	// Accounts the farmer stopped during the update: not started again.
	dropped    map[string]bool
	droppedAll bool
}

var (
	errUpdating   = errors.New("The tool is updating. Your accounts start again by themselves when it reopens.")
	errUpdateBusy = errors.New("The update is already being installed.")
	errNoRetry    = errors.New("No update download is waiting to be tried again.")
)

// retryDelay is the wait after the n-th failed try (n from 0): 1, 2, 5,
// 10 minutes, then every 10 minutes.
func retryDelay(n int) time.Duration {
	switch n {
	case 0:
		return time.Minute
	case 1:
		return 2 * time.Minute
	case 2:
		return 5 * time.Minute
	}
	return 10 * time.Minute
}

// runLocked returns errUpdating while an update holds the accounts.
func (a *App) runLocked() error {
	a.flowMu.Lock()
	defer a.flowMu.Unlock()
	if a.flow != nil && a.flow.locked {
		return errUpdating
	}
	return nil
}

// noteStopped records accounts the farmer stopped (nil = all) while an
// update is under way, so they are not started again after it.
func (a *App) noteStopped(uids []string) {
	a.flowMu.Lock()
	defer a.flowMu.Unlock()
	f := a.flow
	if f == nil {
		return
	}
	if uids == nil {
		f.droppedAll = true
		return
	}
	for _, u := range uids {
		f.dropped[u] = true
	}
}

// keepRestart is uids once each, without the ones the farmer stopped.
func (a *App) keepRestart(uids []string) []string {
	a.flowMu.Lock()
	defer a.flowMu.Unlock()
	f := a.flow
	out := []string{}
	seen := map[string]bool{}
	for _, u := range uids {
		if seen[u] || (f != nil && (f.droppedAll || f.dropped[u])) {
			continue
		}
		seen[u] = true
		out = append(out, u)
	}
	return out
}

// setUpdState keeps the update state for State() and sends it. retryAt is
// when the next try starts (phase retrying). Sent under flowMu so the
// events keep the order of the changes.
func (a *App) setUpdState(s UpdateState, retryAt time.Time) {
	a.flowMu.Lock()
	defer a.flowMu.Unlock()
	a.updState = &s
	a.retryAt = retryAt
	a.emit(eventUpdateState, s)
}

// currentUpdState is the update state with the retry countdown brought up
// to now (nil when no update is under way).
func (a *App) currentUpdState() *UpdateState {
	a.flowMu.Lock()
	defer a.flowMu.Unlock()
	if a.updState == nil {
		return nil
	}
	s := *a.updState
	if s.Phase == phaseRetrying {
		s.RetryInSec = ceilSec(a.retryAt.Sub(a.d.Now()))
	}
	return &s
}

func ceilSec(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return int((d + time.Second - 1) / time.Second)
}

// inFlight counts the accounts in the middle of a job.
func (a *App) inFlight() int {
	n := 0
	for _, s := range a.eng.Snapshot() {
		if s.CurrentKind != "" {
			n++
		}
	}
	return n
}

// refreshFinishing sends the new number of jobs in hand while the update
// waits for them.
func (a *App) refreshFinishing() {
	n := a.inFlight()
	a.flowMu.Lock()
	defer a.flowMu.Unlock()
	s := a.updState
	if s == nil || s.Phase != phaseFinishing || s.InFlight == n {
		return
	}
	c := *s
	c.InFlight = n
	a.updState = &c
	a.emit(eventUpdateState, c)
}

// liveList lists the accounts with a run loop, in engine order.
func (a *App) liveList() []string {
	var out []string
	for _, s := range a.eng.Snapshot() {
		if active(s) {
			out = append(out, s.UID)
		}
	}
	return out
}

// target is the release to install: the newer one in the manifest, else
// the one the last check found.
func (a *App) target() *selfupdate.Release {
	a.updMu.Lock()
	defer a.updMu.Unlock()
	if rel := selfupdate.Newer(a.manifest, a.d.Version); rel != nil {
		return rel
	}
	return a.release
}

func (a *App) targetVersion() string {
	if rel := a.target(); rel != nil {
		return rel.Version
	}
	return ""
}

// ---- resume after an update ----

// loadResume reads the record of an update and deletes it at once, so a
// crash while starting never starts the accounts twice. Without a
// connection the accounts cannot run, so the record is dropped.
func (a *App) loadResume(connected bool) {
	log := a.store.Logger()
	rec, found, err := a.store.LoadResume()
	if err != nil {
		log.Warn("app: read resume record", "err", err)
	}
	if !found {
		return
	}
	if err := a.store.ClearResume(); err != nil {
		log.Warn("app: clear resume record", "err", err)
	}
	if !connected {
		log.Info("app: not connected, accounts from the update not started", "accounts", len(rec.UIDs))
		return
	}
	tries := 0
	if rec.FromVersion == a.d.Version {
		// The installer ran but this is still the old version.
		tries = rec.Tries + 1
		log.Warn("app: the update did not apply", "version", a.d.Version, "to", rec.ToVersion, "tries", tries)
	}
	if age := a.d.Now().Sub(rec.SavedAt); age > time.Hour {
		log.Info("app: old resume record", "age", age.Round(time.Minute).String())
	}
	a.flowMu.Lock()
	a.carry, a.carryTries = rec.UIDs, tries
	a.flowMu.Unlock()
}

// takeCarry hands out the accounts of the resume record once.
func (a *App) takeCarry() ([]string, int) {
	a.flowMu.Lock()
	defer a.flowMu.Unlock()
	uids, tries := a.carry, a.carryTries
	a.carry, a.carryTries = nil, 0
	return uids, tries
}

// resumeAccounts starts the accounts that ran before the update (once).
// Accounts that need a fix first stay stopped, as with Run all.
func (a *App) resumeAccounts() {
	uids, _ := a.takeCarry()
	if len(uids) == 0 || !a.isConnected() || a.runLocked() != nil {
		return
	}
	a.acctMu.Lock()
	a.noteStatesLocked()
	start := a.runnableLocked(uids)
	a.eng.Start(start...)
	a.acctMu.Unlock()
	a.store.Logger().Info("app: accounts started again after the update", "accounts", len(start))
}

// afterCheck runs after each update check: a mandatory release starts the
// automatic update; otherwise the accounts of the last update start (the
// first time only), so they never start just before a mandatory update.
func (a *App) afterCheck() {
	if a.mandatory() {
		a.startMandatory()
		return
	}
	a.resumeAccounts()
}

// ---- mandatory (automatic) update ----

// maybeMandatory starts the automatic update when it is due.
func (a *App) maybeMandatory() {
	if a.mandatory() || a.eng.Updating() {
		a.startMandatory()
	}
}

// startMandatory starts the automatic update once; false when an update is
// already under way (a failed "Update now" calls maybeMandatory after).
func (a *App) startMandatory() bool {
	a.flowMu.Lock()
	if a.flow != nil {
		a.flowMu.Unlock()
		return false
	}
	a.flow = &updateFlow{mandatory: true, locked: true, dropped: map[string]bool{}}
	carry, tries := a.carry, a.carryTries
	a.carry, a.carryTries = nil, 0
	a.flowMu.Unlock()
	go a.runMandatory(carry, tries)
	return true
}

// runMandatory is the automatic update: no new jobs, wait (bounded) for
// the jobs in hand, stop every account, then download and install, trying
// again until it works or the app exits.
func (a *App) runMandatory(carry []string, tries int) {
	log := a.store.Logger()
	a.eng.EnterUpdateMode()
	restart := append(append([]string(nil), carry...), a.eng.RunningAtUpdate()...)
	log.Warn("app: mandatory update", "to", a.targetVersion(), "accounts", len(restart))
	a.setUpdState(UpdateState{Phase: phaseFinishing, Version: a.targetVersion(), Mandatory: true, InFlight: a.inFlight()}, time.Time{})
	select {
	case <-a.eng.UpdateIdle():
	case <-a.d.After(a.drainWait):
		log.Warn("app: jobs still in hand, updating anyway", "after", a.drainWait.String())
	case <-a.base.Done():
		return
	}
	a.drain()

	fails := tries // an install that did not apply counts as a failed try
	for {
		if fails > 0 && !a.waitRetry(retryDelay(fails-1)) {
			return
		}
		err := a.tryMandatory(restart, tries)
		if err == nil || a.base.Err() != nil {
			return
		}
		log.Warn("app: automatic update failed", "err", err, "retry_in", retryDelay(fails).String())
		fails++
	}
}

// waitRetry waits d (Try again ends it early); false when the app exits.
func (a *App) waitRetry(d time.Duration) bool {
	select { // forget a press made before this wait
	case <-a.retryNow:
	default:
	}
	a.setUpdState(UpdateState{Phase: phaseRetrying, Version: a.targetVersion(), Mandatory: true, RetryInSec: ceilSec(d)}, a.d.Now().Add(d))
	select {
	case <-a.d.After(d):
	case <-a.retryNow:
	case <-a.base.Done():
		return false
	}
	return true
}

// tryMandatory downloads and installs once; nil means the app is quitting.
func (a *App) tryMandatory(restart []string, tries int) error {
	rel := a.target()
	if rel == nil {
		return errNoNewerRelease
	}
	dir, err := a.d.InstallDir()
	if err != nil {
		return fmt.Errorf("app folder: %w", err)
	}
	path, err := a.download(rel, true)
	if err != nil {
		return err
	}
	return a.install(rel, path, dir, a.keepRestart(restart), tries, true)
}

// RetryUpdateNow is Try again: the automatic update downloads now instead
// of waiting for the next try.
func (a *App) RetryUpdateNow() error {
	a.flowMu.Lock()
	s := a.updState
	a.flowMu.Unlock()
	if s == nil || s.Phase != phaseRetrying {
		return errNoRetry
	}
	select {
	case a.retryNow <- struct{}{}:
	default:
	}
	return nil
}

// ---- shared steps ----

// download fetches and verifies the installer, sending the percent.
func (a *App) download(rel *selfupdate.Release, mandatory bool) (string, error) {
	ctx, cancel := context.WithTimeout(a.base, installTimeout)
	defer cancel()
	last := -1
	send := func(p int) {
		if p == last {
			return
		}
		last = p
		a.setUpdState(UpdateState{Phase: phaseDownloading, Version: rel.Version, Mandatory: mandatory, Percent: p}, time.Time{})
	}
	send(0)
	return a.d.DownloadUpdate(ctx, rel, func(done, total int64) {
		if total > 0 {
			send(int(min(max(done, 0), total) * 100 / total))
		}
	})
}

// install saves the accounts to start again, starts the installer and
// quits. On error nothing is saved and the app goes on.
func (a *App) install(rel *selfupdate.Release, path, dir string, restart []string, tries int, mandatory bool) error {
	rec := vault.Resume{UIDs: restart, FromVersion: a.d.Version, ToVersion: rel.Version, SavedAt: a.d.Now(), Tries: tries}
	if err := a.store.SaveResume(rec); err != nil {
		// Installing now would lose which accounts were running.
		return fmt.Errorf("save the running accounts: %w", err)
	}
	a.setUpdState(UpdateState{Phase: phaseInstalling, Version: rel.Version, Mandatory: mandatory}, time.Time{})
	if err := a.d.RunInstaller(path, dir); err != nil {
		if cerr := a.store.ClearResume(); cerr != nil {
			a.store.Logger().Warn("app: clear resume record", "err", cerr)
		}
		return err
	}
	a.store.Logger().Info("app: installer started, quitting", "to", rel.Version, "accounts", len(restart))
	a.QuitNow()
	return nil
}

// ---- Update now ----

// InstallUpdate is Update now: it downloads the release found by
// CheckUpdate and verifies it while the accounts keep running, then stops
// them (a job in hand is finished and reported, at most 45 s), saves which
// were running, starts the installer into the app's folder and quits. The
// installer waits until the app has exited, then starts the new version,
// which starts those accounts again. When the update is mandatory it is the
// automatic update instead.
func (a *App) InstallUpdate() error {
	if a.mandatory() || a.eng.Updating() {
		if a.startMandatory() {
			return nil
		}
		return errUpdateBusy
	}
	a.updMu.Lock()
	rel := a.release
	a.updMu.Unlock()
	if rel == nil {
		return errors.New("No update to install. Check for updates first.")
	}
	a.flowMu.Lock()
	if a.flow != nil {
		a.flowMu.Unlock()
		return errUpdateBusy
	}
	a.flow = &updateFlow{dropped: map[string]bool{}}
	a.flowMu.Unlock()

	dir, err := a.d.InstallDir()
	if err != nil {
		return a.endUpdate(errors.New("Could not find the app folder for the update."))
	}
	path, err := a.download(rel, false)
	if err != nil {
		return a.endUpdate(err)
	}
	live := a.liveList()
	a.flowMu.Lock()
	a.flow.locked = true
	a.flowMu.Unlock()
	a.setUpdState(UpdateState{Phase: phaseFinishing, Version: rel.Version, InFlight: a.inFlight()}, time.Time{})
	a.drain()
	restart := a.keepRestart(live)
	if err := a.install(rel, path, dir, restart, 0, false); err != nil {
		// No update after all: carry on where the user was.
		if len(restart) > 0 && a.isConnected() {
			a.eng.Start(restart...)
		}
		return a.endUpdate(err)
	}
	return nil
}

// endUpdate ends an "Update now" that did not install: the lock is lifted,
// the frontend gets a null updateState, and a mandatory update found
// meanwhile starts.
func (a *App) endUpdate(err error) error {
	a.flowMu.Lock()
	a.flow, a.updState, a.retryAt = nil, nil, time.Time{}
	a.emit(eventUpdateState, nil)
	a.flowMu.Unlock()
	a.maybeMandatory()
	return err
}

// exeDir is the folder of the running executable.
func exeDir() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return filepath.Dir(exe), nil
}

func downloadUpdate(ctx context.Context, rel *selfupdate.Release, progress func(done, total int64)) (string, error) {
	dir := filepath.Join(os.TempDir(), "Like4LikesTool-update")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return selfupdate.DownloadProgress(ctx, rel, dir, progress)
}
