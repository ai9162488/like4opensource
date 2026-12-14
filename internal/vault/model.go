package vault

import (
	"time"

	"like4likes-tool/internal/fb"
)

// Settings are the user-wide options.
type Settings struct {
	APIToken      string   `json:"apiToken"`
	Theme         string   `json:"theme"`
	Parallel      int      `json:"parallel"`
	DelayMinSec   int      `json:"delayMinSec"`
	DelayMaxSec   int      `json:"delayMaxSec"`
	DailyCap      int      `json:"dailyCap"`
	Kinds         []string `json:"kinds"`
	ProxyFallback string   `json:"proxyFallback"`
}

// DefaultSettings returns the factory defaults.
func DefaultSettings() Settings {
	return Settings{
		Theme:         "dark",
		Parallel:      5,
		DelayMinSec:   8,
		DelayMaxSec:   15,
		DailyCap:      60,
		Kinds:         []string{"follow", "like_page", "like", "love", "care", "haha", "wow", "sad", "angry"},
		ProxyFallback: "direct",
	}
}

// Account is one Facebook account the tool works with.
type Account struct {
	UID       string       `json:"uid"`
	Name      string       `json:"name"`
	Login     fb.LoginKind `json:"login"`
	Secret    string       `json:"secret"`
	Cookie    string       `json:"cookie"` // token logins: the session cookie the token came from; never shown or logged
	Proxy     string       `json:"proxy"`
	UA        string       `json:"ua"`
	IsPage    bool         `json:"isPage"`
	Enabled   bool         `json:"enabled"`
	Kinds     []string     `json:"kinds"`
	DailyCap  *int         `json:"dailyCap"`
	State     string       `json:"state"`
	StateNote string       `json:"stateNote"`
	AddedAt   time.Time    `json:"addedAt"`
	CheckedAt time.Time    `json:"checkedAt"`
}

// DayStats are the totals for one local day.
type DayStats struct {
	Total     float64            `json:"total"`
	Done      int                `json:"done"`
	Failed    int                `json:"failed"`
	Skipped   int                `json:"skipped"`
	ByHour    [24]float64        `json:"byHour"`
	ByUID     map[string]float64 `json:"byUid"`
	JobsByUID map[string]int     `json:"jobsByUid"`
}

// Holds are the engine's per-account limits that must survive a restart.
// Times are wall clock.
type Holds struct {
	// Blocks: uid -> job type -> blocked until (Facebook limited the type).
	Blocks map[string]map[string]time.Time `json:"blocks"`
	// Pauses: uid -> pause (after repeated failures).
	Pauses map[string]Pause `json:"pauses"`
}

// Resume is written right before an update's installer runs: the accounts
// that were running, started again once by the next start of the tool.
type Resume struct {
	UIDs []string `json:"uids"`
	// FromVersion ran the installer; ToVersion is the version installed.
	FromVersion string    `json:"fromVersion"`
	ToVersion   string    `json:"toVersion"`
	SavedAt     time.Time `json:"savedAt"`
	// Tries counts earlier installs of this update that did not apply (the
	// tool came back on FromVersion).
	Tries int `json:"tries"`
	// InstallerRan: written for the installer run (false: written while the
	// update was still finishing jobs, downloading or waiting to retry).
	InstallerRan bool `json:"installerRan"`
}

// Pause keeps an account from fetching tasks until Until.
type Pause struct {
	Until time.Time `json:"until"`
	Note  string    `json:"note"`
}

// Mask keeps only the first 6 characters of a secret so it is safe to log or
// show. Secrets shorter than 7 characters keep only their first character.
func Mask(secret string) string {
	if secret == "" {
		return ""
	}
	r := []rune(secret)
	if len(r) < 7 {
		return string(r[:1]) + "…"
	}
	return string(r[:6]) + "…"
}
