package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	// DoneBytes / TotalBytes of the download (phase downloading; TotalBytes
	// 0 when the server gives no size).
	DoneBytes  int64 `json:"doneBytes"`
	TotalBytes int64 `json:"totalBytes"`
	// Restart: the accounts that start again after the update, without the
	// ones the farmer stopped meanwhile (never null). Empty while "Update
	// now" downloads: the accounts are not held yet.
	Restart []string `json:"restart"`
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
	// Mandatory update: the accounts to start again (before dropped is
	// applied), kept in the resume record from the moment they are known,
	// so closing the tool (or installing by hand) never loses them.
	restart  []string
	recorded bool
	toVer    string
	tries    int
	// installerRan: the record was written for the installer run.
	installerRan bool
}

var (
	errUpdating   = errors.New("The tool is updating. Your accounts start again by themselves when it reopens.")
	errUpdateBusy = errors.New("The update is already being installed.")
	errNoRetry    = errors.New("No update download is waiting to be tried again.")
	// errClosing: the farmer closed the tool; the installer is not started
	// (it would open the tool again).
	errClosing = errors.New("The tool is closing.")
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

// runLocked returns errUpdating while an update holds the accounts (or
// the first update check decides whether the saved mandatory release still
// applies).
func (a *App) runLocked() error {
	a.flowMu.Lock()
	defer a.flowMu.Unlock()
	if a.checkHold || (a.flow != nil && a.flow.locked) {
		return errUpdating
	}
	return nil
}

// releaseCheckHold ends the hold of a start with a saved mandatory release.
func (a *App) releaseCheckHold() {
	a.flowMu.Lock()
	a.checkHold = false
	a.flowMu.Unlock()
}

// noteStopped records accounts the farmer stopped (nil = all) while an
// update holds the accounts, so they are not started again after it. A Stop
// during an "Update now" download is not kept: the farmer may start the
// account again, and the running ones are read after the download. Unless
// the engine is in update mode meanwhile: no account runs again in this
// run, and the automatic update that takes over starts the ones that ran.
func (a *App) noteStopped(uids []string) {
	a.flowMu.Lock()
	defer a.flowMu.Unlock()
	f := a.flow
	if f == nil || (!f.locked && !a.eng.Updating()) {
		return
	}
	if uids == nil {
		f.droppedAll = true
	} else {
		for _, u := range uids {
			f.dropped[u] = true
		}
	}
	if f.recorded {
		a.saveRecordLocked()
	}
	a.resendUpdStateLocked()
}

// dropCarry forgets saved accounts of the last update the farmer stopped
// or removed (nil = all) before they started again, on disk too.
func (a *App) dropCarry(uids []string) {
	a.flowMu.Lock()
	defer a.flowMu.Unlock()
	if len(a.carry) == 0 {
		return
	}
	drop := map[string]bool{}
	for _, u := range uids {
		drop[u] = true
	}
	keep := []string{}
	for _, u := range a.carry {
		if uids != nil && !drop[u] {
			keep = append(keep, u)
		}
	}
	if len(keep) == len(a.carry) {
		return
	}
	a.carry = keep
	if len(keep) > 0 {
		a.saveCarryLocked()
		return
	}
	a.carry = nil
	if a.flow == nil || !a.flow.recorded {
		if err := a.store.ClearResume(); err != nil {
			a.store.Logger().Warn("app: clear resume record", "err", err)
		}
	}
}

// filter is uids once each, without the ones the farmer stopped.
func (f *updateFlow) filter(uids []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, u := range uids {
		if seen[u] || f.droppedAll || f.dropped[u] {
			continue
		}
		seen[u] = true
		out = append(out, u)
	}
	return out
}

// saveRecordLocked writes the resume record of the mandatory update from
// the flow (flowMu held, so a late Stop never overwrites a newer record).
func (a *App) saveRecordLocked() {
	f := a.flow
	rec := vault.Resume{UIDs: f.filter(f.restart), FromVersion: a.d.Version, ToVersion: f.toVer,
		SavedAt: a.d.Now(), Tries: f.tries, InstallerRan: f.installerRan}
	if err := a.store.SaveResume(rec); err != nil {
		a.store.Logger().Warn("app: save resume record", "err", err)
	}
}

// keepRestart is uids once each, without the ones the farmer stopped.
func (a *App) keepRestart(uids []string) []string {
	a.flowMu.Lock()
	defer a.flowMu.Unlock()
	if a.flow == nil {
		return (&updateFlow{}).filter(uids)
	}
	return a.flow.filter(uids)
}

// setUpdState keeps the update state for State() and sends it. retryAt is
// when the next try starts (phase retrying). Sent under flowMu so the
// events keep the order of the changes.
func (a *App) setUpdState(s UpdateState, retryAt time.Time) {
	a.flowMu.Lock()
	defer a.flowMu.Unlock()
	s.Restart = a.heldLocked()
	a.updState = &s
	a.retryAt = retryAt
	a.emit(eventUpdateState, s)
}

// heldLocked lists the accounts the update holds and starts again (flowMu
// held). Never nil.
func (a *App) heldLocked() []string {
	f := a.flow
	if f == nil || !f.locked {
		return []string{}
	}
	return f.filter(f.restart)
}

// resendUpdStateLocked sends the update state again when the accounts to
// start again changed (flowMu held). The retry countdown is brought up to
// now, so the UI does not start it over.
func (a *App) resendUpdStateLocked() {
	if a.updState == nil {
		return
	}
	r := a.heldLocked()
	if slices.Equal(r, a.updState.Restart) {
		return
	}
	c := *a.updState
	c.Restart = r
	a.updState = &c
	if c.Phase == phaseRetrying {
		c.RetryInSec = ceilSec(a.retryAt.Sub(a.d.Now()))
	}
	a.emit(eventUpdateState, c)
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
	s.Restart = append([]string{}, s.Restart...)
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
	finishing := func() *UpdateState {
		if s := a.updState; s != nil && s.Phase == phaseFinishing {
			return s
		}
		return nil
	}
	a.flowMu.Lock()
	s := finishing()
	a.flowMu.Unlock()
	if s == nil { // no update waiting for jobs: no engine snapshot
		return
	}
	n := a.inFlight()
	a.flowMu.Lock()
	defer a.flowMu.Unlock()
	if s = finishing(); s == nil || s.InFlight == n {
		return
	}
	c := *s
	c.InFlight = n
	c.Restart = a.heldLocked()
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

// loadResume reads the record of an update. The accounts wait in memory
// (carry) until they can start (resumeAccounts: after the first update
// check, or after Connect). The record stays on disk, rewritten as "no
// install pending" (FromVersion = this version, InstallerRan false, Tries
// counting an install that did not apply), so a crash before they start
// keeps them; resumeAccounts deletes it right before starting them, so a
// crash after that never starts them twice.
func (a *App) loadResume(connected bool) {
	log := a.store.Logger()
	rec, found, err := a.store.LoadResume()
	if err != nil {
		log.Warn("app: read resume record", "err", err)
	}
	if !found {
		return
	}
	if !connected {
		log.Info("app: not connected, accounts from the update start after connecting", "accounts", len(rec.UIDs))
	}
	tries := rec.Tries
	switch {
	case rec.FromVersion != a.d.Version:
		// Written by another version: the update applied, its failed
		// tries are over.
		tries = 0
	case rec.InstallerRan:
		// The installer ran but this is still the old version.
		tries++
		log.Warn("app: the update did not apply", "version", a.d.Version, "to", rec.ToVersion, "tries", tries)
	}
	if age := a.d.Now().Sub(rec.SavedAt); age > time.Hour {
		log.Info("app: old resume record", "age", age.Round(time.Minute).String())
	}
	a.flowMu.Lock()
	defer a.flowMu.Unlock()
	a.carryTries, a.carryTo = tries, rec.ToVersion
	if len(rec.UIDs) == 0 {
		// Nothing to start: the record has done its job. The failed-install
		// count stays in memory for this run only.
		if err := a.store.ClearResume(); err != nil {
			log.Warn("app: clear resume record", "err", err)
		}
		return
	}
	a.carry = rec.UIDs
	a.saveCarryLocked()
}

// saveCarryLocked writes the accounts not started yet as the resume record
// (flowMu held, like every record write, so it never overwrites a newer
// record of an update). FromVersion is this version and InstallerRan
// false: no install is pending, and carryTries already counts an install
// that did not apply.
func (a *App) saveCarryLocked() {
	if len(a.carry) == 0 || (a.flow != nil && a.flow.recorded) {
		return
	}
	rec := vault.Resume{UIDs: a.carry, FromVersion: a.d.Version, ToVersion: a.carryTo, SavedAt: a.d.Now(), Tries: a.carryTries}
	if err := a.store.SaveResume(rec); err != nil {
		a.store.Logger().Warn("app: save accounts to start later", "err", err)
	}
}

// putCarry gives back saved accounts that could not start (and saves them
// again), once each.
func (a *App) putCarry(uids []string, tries int) {
	if len(uids) == 0 {
		return
	}
	a.flowMu.Lock()
	defer a.flowMu.Unlock()
	a.carry = (&updateFlow{}).filter(append(append([]string(nil), uids...), a.carry...))
	a.carryTries = max(a.carryTries, tries)
	a.saveCarryLocked()
}

// keepCarry saves the accounts of the last update that have not started
// yet, at exit, so the next start runs them.
func (a *App) keepCarry() {
	a.flowMu.Lock()
	defer a.flowMu.Unlock()
	a.saveCarryLocked()
}

// keepUpdateNowLocked runs when the tool closes (flowMu held): an "Update
// now" that holds the accounts and has not started its installer ends
// without installing, so the accounts it holds join the saved ones and
// start at the next start, as after an update. Saved at once and again at
// the end of the exit (keepCarry).
func (a *App) keepUpdateNowLocked() {
	f := a.flow
	if f == nil || f.mandatory || !f.locked || f.installerRan {
		return
	}
	a.carry = f.filter(append(append([]string(nil), f.restart...), a.carry...))
	a.carryTries = max(a.carryTries, f.tries)
	a.saveCarryLocked()
}

// resumeAccounts starts the accounts that ran before the update (once).
// Accounts that need a fix first stay stopped, as with Run all. When they
// cannot start yet they are kept (and saved at exit): not connected, they
// start after Connect; while an update holds the accounts, it takes them
// along (InstallUpdate) or a later check starts them.
func (a *App) resumeAccounts() {
	connected := a.isConnected()
	// One flowMu section: the checks, taking the accounts, deleting the
	// record and starting them. No update can start in between (it would
	// miss these accounts or have its record overwritten), and the record
	// is deleted right before they start (at most once, even after a crash).
	a.flowMu.Lock()
	if len(a.carry) == 0 || !connected || a.closing || a.checkHold || (a.flow != nil && a.flow.locked) {
		a.flowMu.Unlock()
		return
	}
	uids := a.carry
	a.carry = nil
	if err := a.store.ClearResume(); err != nil {
		a.store.Logger().Warn("app: clear resume record", "err", err)
	}
	a.acctMu.Lock()
	a.noteStatesLocked()
	start := a.runnableLocked(uids)
	a.eng.Start(start...)
	a.acctMu.Unlock()
	a.flowMu.Unlock()
	a.store.Logger().Info("app: accounts started again after the update", "accounts", len(start))
}

// afterCheck runs after each update check: a mandatory release starts the
// automatic update; otherwise the accounts of the last update start (the
// first time only), so they never start just before a mandatory update.
// A failed check leaves the saved manifest, so offline it still decides.
func (a *App) afterCheck() {
	if a.mandatory() {
		a.startMandatory() // locks before the startup hold ends
		a.releaseCheckHold()
		return
	}
	a.releaseCheckHold()
	if a.target() == nil {
		a.wakeRetry() // an automatic update waiting to retry ends now (withdrawn)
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
// already under way (a failed "Update now" calls maybeMandatory after), the
// tool is closing, or no update is due any more (checked again under flowMu:
// a withdrawn update, endMandatory, may have ended right before).
func (a *App) startMandatory() bool {
	a.flowMu.Lock()
	if a.flow != nil || a.closing || !(a.mandatory() || a.eng.Updating()) {
		a.flowMu.Unlock()
		return false
	}
	carry, tries := a.carry, a.carryTries
	a.carry, a.carryTries = nil, 0
	a.flow = &updateFlow{mandatory: true, locked: true, dropped: map[string]bool{}, tries: tries}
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
	toVer := a.targetVersion()
	log.Warn("app: mandatory update", "to", toVer, "accounts", len(restart))
	a.flowMu.Lock()
	a.flow.restart, a.flow.toVer, a.flow.recorded = restart, toVer, true
	a.saveRecordLocked()
	a.flowMu.Unlock()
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
		if a.withdrawn() {
			a.endMandatory()
			return
		}
		err := a.tryMandatory()
		if err == nil || a.base.Err() != nil || a.isClosing() {
			return
		}
		log.Warn("app: automatic update failed", "err", err, "retry_in", retryDelay(fails).String())
		fails++
	}
}

// withdrawn reports that the automatic update has nothing left to install:
// the last manifest no longer requires a newer tool nor lists one (the
// owner published this version again).
func (a *App) withdrawn() bool {
	return !a.mandatory() && a.target() == nil
}

func (a *App) isClosing() bool {
	a.flowMu.Lock()
	defer a.flowMu.Unlock()
	return a.closing
}

// wakeRetry ends the wait of an automatic update waiting to try again, so
// it looks at the last manifest now.
func (a *App) wakeRetry() {
	a.flowMu.Lock()
	defer a.flowMu.Unlock()
	if a.flow == nil || !a.flow.mandatory || a.updState == nil || a.updState.Phase != phaseRetrying {
		return
	}
	select {
	case a.retryNow <- struct{}{}:
	default:
	}
}

// endMandatory ends an automatic update whose release was withdrawn,
// without an app restart: the engine fetches again, the update strip goes,
// and the accounts it held start again (without the ones the farmer stopped
// and the ones needing a fix), or wait for Connect / the next start. One
// flowMu section, so no update starts in between (startMandatory checks
// again under flowMu).
func (a *App) endMandatory() {
	connected := a.isConnected()
	a.flowMu.Lock()
	defer a.flowMu.Unlock()
	f := a.flow
	restart := f.filter(f.restart)
	a.eng.ExitUpdateMode()
	a.flow, a.updState, a.retryAt = nil, nil, time.Time{}
	a.emit(eventUpdateState, nil)
	a.carryTries = 0 // failed installs of a withdrawn release
	a.store.Logger().Warn("app: the mandatory update was withdrawn, accounts run again", "accounts", len(restart))
	if len(restart) == 0 || !connected || a.closing {
		// Nothing to start now: kept for Connect / the next start.
		a.carry = (&updateFlow{}).filter(append(restart, a.carry...))
		if len(a.carry) > 0 {
			a.saveCarryLocked()
		} else if err := a.store.ClearResume(); err != nil {
			a.store.Logger().Warn("app: clear resume record", "err", err)
		}
		return
	}
	if err := a.store.ClearResume(); err != nil {
		a.store.Logger().Warn("app: clear resume record", "err", err)
	}
	a.acctMu.Lock()
	a.noteStatesLocked()
	a.eng.Start(a.runnableLocked(restart)...)
	a.acctMu.Unlock()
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
func (a *App) tryMandatory() error {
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
	return a.install(rel, path, dir, nil)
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
	// Sent at once when the size becomes known, then on each whole-percent
	// change (each whole MB while the size is unknown).
	last, lastTotal := int64(-1), int64(-1)
	send := func(done, total int64) {
		done = max(done, 0)
		p, key := 0, done>>20
		if total > 0 {
			done = min(done, total)
			p = int(done * 100 / total)
			key = int64(p)
		} else {
			total = 0
		}
		if key == last && total == lastTotal {
			return
		}
		last, lastTotal = key, total
		a.setUpdState(UpdateState{Phase: phaseDownloading, Version: rel.Version, Mandatory: mandatory, Percent: p,
			DoneBytes: done, TotalBytes: total}, time.Time{})
	}
	send(0, 0)
	return a.d.DownloadUpdate(ctx, rel, send)
}

// install saves the accounts to start again, starts the installer and
// quits. live is the "Update now" restart set; nil for the mandatory update
// (its set is on the flow). On error the app goes on: "Update now" deletes
// the record (it restarts the accounts itself), the mandatory update keeps
// it, marked as not installed.
func (a *App) install(rel *selfupdate.Release, path, dir string, live []string) error {
	a.flowMu.Lock()
	if a.closing { // the farmer closed the tool: never open it again
		a.flowMu.Unlock()
		return errClosing
	}
	f := a.flow
	mandatory := f.mandatory
	if mandatory {
		f.toVer = rel.Version
	} else {
		f.restart = live
	}
	// installerRan also tells a closing tool (keepUpdateNowLocked) that
	// "Update now" has its record and installer.
	f.installerRan = true
	rec := vault.Resume{UIDs: f.filter(f.restart), FromVersion: a.d.Version, ToVersion: rel.Version,
		SavedAt: a.d.Now(), Tries: f.tries, InstallerRan: true}
	err := a.store.SaveResume(rec)
	if err != nil {
		f.installerRan = false
	}
	a.flowMu.Unlock()
	if err != nil {
		// Installing now would lose which accounts were running.
		return fmt.Errorf("save the running accounts: %w", err)
	}
	a.setUpdState(UpdateState{Phase: phaseInstalling, Version: rel.Version, Mandatory: mandatory}, time.Time{})
	if err := a.d.RunInstaller(path, dir); err != nil {
		a.flowMu.Lock()
		a.flow.installerRan = false
		if mandatory {
			a.saveRecordLocked()
		} else if cerr := a.store.ClearResume(); cerr != nil {
			a.store.Logger().Warn("app: clear resume record", "err", cerr)
		}
		a.flowMu.Unlock()
		return err
	}
	a.store.Logger().Info("app: installer started, quitting", "to", rel.Version, "accounts", len(rec.UIDs))
	a.QuitNow()
	return nil
}

// ---- Update now ----

// InstallUpdate is Update now: it downloads the release found by
// CheckUpdate and verifies it while the accounts keep running, then stops
// them (a job in hand is finished and reported, at most drainWait), saves which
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
	// A mandatory release (or like4likes' UPDATE_REQUIRED) came up during
	// the download: the automatic update takes over (the accounts running
	// when update mode began are in its list).
	if a.handOver(nil) {
		return nil
	}
	a.flowMu.Lock()
	if a.closing {
		a.flowMu.Unlock()
		return a.endUpdate(nil)
	}
	// Locked and read in one flowMu section: no Start slips in, and a
	// closing tool always finds the list (keepUpdateNowLocked). Shown as
	// "starts again after the update", with the saved accounts not started
	// yet.
	a.flow.locked = true
	live := a.liveList()
	a.flow.restart = append(append([]string(nil), live...), a.carry...)
	a.flowMu.Unlock()
	a.setUpdState(UpdateState{Phase: phaseFinishing, Version: rel.Version, InFlight: a.inFlight()}, time.Time{})
	a.drainUpdate()
	a.flowMu.Lock()
	if a.closing || a.base.Err() != nil {
		// The farmer closed the tool while the jobs finished: no installer
		// (it would open the tool again). The exit keeps the accounts for
		// the next start (keepUpdateNowLocked at the start of shutdown).
		a.flowMu.Unlock()
		return a.endUpdate(nil)
	}
	carry, tries := a.carry, a.carryTries // saved by the last update, not started yet
	a.carry, a.carryTries = nil, 0
	live = append(live, carry...)
	a.flow.tries = tries // a failed install counted earlier stays counted
	a.flowMu.Unlock()
	// Update mode began while the jobs finished: the loops were already
	// stopping, so the automatic update gets this list.
	if a.handOver(live) {
		return nil
	}
	if err := a.install(rel, path, dir, live); err != nil {
		// No update after all: carry on where the user was (without the
		// accounts stopped meanwhile, and the ones needing a fix).
		switch {
		case a.isClosing():
			// Never started during the exit: kept for the next start
			// (keepUpdateNowLocked kept them too unless the installer was
			// starting).
			a.putCarry(a.keepRestart(live), tries)
		case a.isConnected():
			if restart := a.keepRestart(live); len(restart) > 0 {
				a.acctMu.Lock()
				a.noteStatesLocked()
				a.eng.Start(a.runnableLocked(restart)...)
				a.acctMu.Unlock()
			}
		default:
			a.putCarry(a.keepRestart(carry), tries) // cannot start now: keep them for later
		}
		return a.endUpdate(err)
	}
	return nil
}

// handOver turns the "Update now" under way into the automatic update when
// a mandatory release or update mode came up meanwhile: the release to
// install is the mandatory one, the accounts held stay held (prior: the
// ones read before the stop; the ones the farmer stopped stay out), and the
// saved accounts not started yet join them. False when no update is due or
// the tool is closing.
func (a *App) handOver(prior []string) bool {
	if !a.mandatory() && !a.eng.Updating() {
		return false
	}
	a.flowMu.Lock()
	f := a.flow
	if a.closing || f == nil || f.mandatory {
		a.flowMu.Unlock()
		return false
	}
	f.mandatory, f.locked = true, true
	carry := a.carry
	f.tries = max(f.tries, a.carryTries)
	a.carry, a.carryTries = nil, 0
	tries := f.tries
	a.flowMu.Unlock()
	a.store.Logger().Warn("app: update now becomes the automatic update", "accounts", len(prior)+len(carry))
	go a.runMandatory(append(append([]string(nil), prior...), carry...), tries)
	return true
}

// drainUpdate stops every account and waits for the jobs in hand to be
// finished and reported, at most drainWait (like the automatic update; not
// the 45 s of an exit). Not update mode: if the install fails the accounts
// start again in this run.
func (a *App) drainUpdate() {
	a.eng.StopAll()
	done := make(chan struct{})
	go func() {
		a.eng.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-a.d.After(a.drainWait):
		a.store.Logger().Warn("app: jobs still in hand, updating anyway", "after", a.drainWait.String())
	case <-a.base.Done():
	}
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

// updateDir is the folder installers are downloaded to.
func updateDir() string { return filepath.Join(os.TempDir(), "Like4LikesTool-update") }

// installerKeep: at startup, files in the update folder younger than this
// are left alone (another copy of the tool may be about to run one).
const installerKeep = time.Hour

// cleanUpdateDir deletes the installers of earlier updates (best effort:
// one still running cannot be deleted and is left). Called at startup
// before any update can start, so never the one about to run.
func (a *App) cleanUpdateDir() {
	dir := a.d.UpdateDir
	if dir == "" {
		return
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	now := a.d.Now()
	n := 0
	for _, e := range ents {
		if !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil || now.Sub(info.ModTime()) < installerKeep {
			continue
		}
		if os.Remove(filepath.Join(dir, e.Name())) == nil {
			n++
		}
	}
	if n > 0 {
		a.store.Logger().Info("app: old installers deleted", "files", n)
	}
}

func downloadUpdate(ctx context.Context, rel *selfupdate.Release, progress func(done, total int64)) (string, error) {
	dir := updateDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return selfupdate.DownloadProgress(ctx, rel, dir, progress)
}
