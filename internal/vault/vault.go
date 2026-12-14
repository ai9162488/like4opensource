// Package vault keeps the tool's data on the user's machine: settings,
// accounts, daily earnings and logs. Everything is plain JSON; writes are
// atomic (temp file + rename) and corrupt files are set aside, never fatal.
package vault

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const logKeepDays = 7

// Store is safe for concurrent use.
type Store struct {
	dir    string
	mu     sync.Mutex
	now    func() time.Time
	logger *slog.Logger
	logf   *os.File
}

// Open prepares the data directory. An empty dir means
// os.UserConfigDir()/Like4LikesTool.
func Open(dir string) (*Store, error) {
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(base, "Like4LikesTool")
	}
	for _, d := range []string{dir, filepath.Join(dir, "stats"), filepath.Join(dir, "logs")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	s := &Store{dir: dir, now: time.Now}
	pruneLogs(filepath.Join(dir, "logs"), s.now().AddDate(0, 0, -logKeepDays))
	name := filepath.Join(dir, "logs", s.now().Format("2006-01-02")+".log")
	f, err := os.OpenFile(name, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	s.logf = f
	s.logger = slog.New(slog.NewTextHandler(f, nil))
	return s, nil
}

// Close releases the log file.
func (s *Store) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.logf != nil {
		_ = s.logf.Close()
		s.logf = nil
		s.logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
}

// Logger returns the text logger writing to logs/YYYY-MM-DD.log.
func (s *Store) Logger() *slog.Logger {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logger
}

func pruneLogs(dir string, cutoff time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".log") {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// LoadSettings returns the saved settings, or defaults when none or corrupt.
func (s *Store) LoadSettings() (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	set := DefaultSettings()
	if _, err := s.readJSON("settings.json", &set); err != nil {
		return DefaultSettings(), err
	}
	return set, nil
}

// SaveSettings writes the settings atomically.
func (s *Store) SaveSettings(set Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeJSON("settings.json", set)
}

// LoadManifest returns the last release manifest saved (raw JSON), or nil
// when none or corrupt.
func (s *Store) LoadManifest() (json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var m json.RawMessage
	if _, err := s.readJSON("manifest.json", &m); err != nil {
		return nil, err
	}
	return m, nil
}

// SaveManifest writes the release manifest atomically.
func (s *Store) SaveManifest(m json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeJSON("manifest.json", m)
}

// LoadResume returns the saved resume record; found is false when there is
// none (or it was corrupt).
func (s *Store) LoadResume() (r Resume, found bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	found, err = s.readJSON("resume.json", &r)
	if err != nil || !found {
		return Resume{}, false, err
	}
	return r, true, nil
}

// SaveResume writes the resume record atomically.
func (s *Store) SaveResume(r Resume) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeJSON("resume.json", r)
}

// ClearResume deletes the resume record (no record is not an error).
func (s *Store) ClearResume() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := os.Remove(filepath.Join(s.dir, "resume.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// LoadAccounts returns the saved accounts (empty when none or corrupt).
func (s *Store) LoadAccounts() ([]Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var accs []Account
	if _, err := s.readJSON("accounts.json", &accs); err != nil {
		return []Account{}, err
	}
	if accs == nil {
		accs = []Account{}
	}
	return accs, nil
}

// SaveAccounts writes the accounts atomically.
func (s *Store) SaveAccounts(accs []Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if accs == nil {
		accs = []Account{}
	}
	return s.writeJSON("accounts.json", accs)
}

// LoadHolds returns the saved engine holds (empty maps when none or corrupt).
func (s *Store) LoadHolds() (Holds, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var h Holds
	_, err := s.readJSON("holds.json", &h)
	if h.Blocks == nil {
		h.Blocks = map[string]map[string]time.Time{}
	}
	if h.Pauses == nil {
		h.Pauses = map[string]Pause{}
	}
	return h, err
}

// SaveHolds writes the engine holds atomically.
func (s *Store) SaveHolds(h Holds) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeJSON("holds.json", h)
}

// AddEarning records one finished task into the stats of the given local day
// (YYYY-MM-DD). outcome is done, failed or skipped; only done adds money.
func (s *Store) AddEarning(day, uid string, amount float64, outcome string) error {
	if outcome != "done" && outcome != "failed" && outcome != "skipped" {
		return fmt.Errorf("vault: unknown outcome %q", outcome)
	}
	rel, err := statsPath(day)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := newDayStats()
	if _, err := s.readJSON(rel, &st); err != nil {
		return err
	}
	normalize(&st)
	switch outcome {
	case "done":
		st.Done++
		st.Total += amount
		st.ByHour[s.now().Hour()] += amount
		st.ByUID[uid] += amount
		st.JobsByUID[uid]++
	case "failed":
		st.Failed++
	case "skipped":
		st.Skipped++
	}
	return s.writeJSON(rel, st)
}

// DayStats returns the totals of one local day (zero values when none).
func (s *Store) DayStats(day string) (DayStats, error) {
	rel, err := statsPath(day)
	if err != nil {
		return DayStats{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := newDayStats()
	if _, err := s.readJSON(rel, &st); err != nil {
		return newDayStats(), err
	}
	normalize(&st)
	return st, nil
}

func newDayStats() DayStats {
	return DayStats{ByUID: map[string]float64{}, JobsByUID: map[string]int{}}
}

func normalize(st *DayStats) {
	if st.ByUID == nil {
		st.ByUID = map[string]float64{}
	}
	if st.JobsByUID == nil {
		st.JobsByUID = map[string]int{}
	}
}

func statsPath(day string) (string, error) {
	if _, err := time.Parse("2006-01-02", day); err != nil {
		return "", fmt.Errorf("vault: bad day %q", day)
	}
	return filepath.Join("stats", day+".json"), nil
}

// readJSON decodes dir/rel into v. Missing file: found=false, v untouched. A
// corrupt file is renamed to <name>.broken-<unix>, logged, and treated as
// missing. A leftover <name>.tmp is ignored. Caller holds s.mu.
func (s *Store) readJSON(rel string, v any) (found bool, err error) {
	path := filepath.Join(s.dir, rel)
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(b, v); err != nil {
		broken := fmt.Sprintf("%s.broken-%d", path, s.now().Unix())
		if rerr := os.Rename(path, broken); rerr != nil {
			s.logger.Error("corrupt file could not be set aside", "file", rel, "err", rerr)
		} else {
			s.logger.Warn("corrupt file set aside, using defaults", "file", rel, "moved_to", filepath.Base(broken), "err", err)
		}
		return false, nil
	}
	return true, nil
}

// writeJSON writes v to dir/rel via <name>.tmp + fsync + rename. Caller holds s.mu.
func (s *Store) writeJSON(rel string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(s.dir, rel)
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := renameRetry(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// Rename retry: on Windows a virus scanner or indexer may hold the target
// open for a moment, which makes the rename fail with access denied or a
// sharing violation.
const (
	renameTries = 10
	renameWait  = 50 * time.Millisecond
)

var (
	// renameFile and renameSleep are replaced in tests.
	renameFile  = os.Rename
	renameSleep = time.Sleep
)

// renameRetry renames, retrying up to renameTries times while the error is
// a transient lock (see renameBusy).
func renameRetry(from, to string) error {
	var err error
	for i := 0; i < renameTries; i++ {
		if i > 0 {
			renameSleep(renameWait)
		}
		if err = renameFile(from, to); err == nil || !renameBusy(err) {
			return err
		}
	}
	return err
}
