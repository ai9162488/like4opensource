// Package l4l is the client for the like4likes task API (plain JSON over HTTPS).
package l4l

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// DefaultBaseURL is the production like4likes site.
const DefaultBaseURL = "https://web.like4likes.com"

// ToolAPI is the tool generation sent as X-Tool-Version on every
// like4likes call until the release manifest says otherwise. The server
// hands out tasks only to the newest generation; it starts a new one each
// time a release is published as mandatory.
const ToolAPI = "like4likes_1"

const (
	addChunk      = 1000
	maxRetryAfter = 5 * time.Minute
)

// Client talks to like4likes. Calls go direct (no proxy).
type Client struct {
	BaseURL, Token string
	HTTP           *http.Client
	// Generation gives the tool generation to send as X-Tool-Version at each
	// call; nil or "" sends ToolAPI.
	Generation func() string
}

// New builds a client; an empty baseURL selects DefaultBaseURL.
func New(baseURL, token string) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Token:   token,
		HTTP:    &http.Client{Timeout: 30 * time.Second},
	}
}

// Profile is the like4likes account behind the token.
type Profile struct {
	Username string
	Balance  float64
	Currency string
}

// Task is one job handed out by like4likes. Reward is in credits; the
// per-task earning is Reward/1000 in the profile currency.
type Task struct {
	JobID, Kind, Network, Target, Detail, ObjectID, OpenURL string
	Reward                                                  float64
}

// AddResult sums the answers of /api/accounts/add.
type AddResult struct {
	Added, Already int
	Invalid        []string
	Frozen         bool
}

type envelope struct {
	OK      bool     `json:"ok"`
	Error   string   `json:"error"`
	Reasons []string `json:"reasons"`
}

func busy(status int, cause error) *APIError {
	return &APIError{Code: CodeBusy, HTTP: status, cause: cause}
}

// do sends one request and decodes a successful body into out (if non-nil).
// Every failure is an *APIError.
func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return &APIError{Code: CodeBadRequest}
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, rd)
	if err != nil {
		return busy(0, err)
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	sent := c.generation()
	req.Header.Set("X-Tool-Version", sent)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return busy(0, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return busy(resp.StatusCode, err)
	}
	var env envelope
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&env); err != nil {
		return busy(resp.StatusCode, err)
	}
	if env.OK && resp.StatusCode < 400 {
		if out == nil {
			return nil
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(out); err != nil {
			return busy(resp.StatusCode, err)
		}
		return nil
	}
	if env.Error == "" {
		return busy(resp.StatusCode, nil)
	}
	ae := &APIError{Code: env.Error, HTTP: resp.StatusCode, Reasons: env.Reasons, Generation: sent}
	if s := resp.Header.Get("Retry-After"); s != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && n > 0 {
			if n >= int(maxRetryAfter/time.Second) {
				ae.RetryAfter = maxRetryAfter
			} else {
				ae.RetryAfter = time.Duration(n) * time.Second
			}
		}
	}
	return ae
}

func (c *Client) generation() string {
	if c.Generation != nil {
		if g := strings.TrimSpace(c.Generation()); g != "" {
			return g
		}
	}
	return ToolAPI
}

// Me returns the account behind the token.
func (c *Client) Me(ctx context.Context) (Profile, error) {
	var r struct {
		Account struct {
			Username string  `json:"username"`
			Balance  float64 `json:"balance"`
			Currency string  `json:"currency"`
		} `json:"account"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/me", nil, &r); err != nil {
		return Profile{}, err
	}
	return Profile{Username: r.Account.Username, Balance: r.Account.Balance, Currency: r.Account.Currency}, nil
}

// FetchTasks asks for up to limit tasks for one Facebook account UID.
func (c *Client) FetchTasks(ctx context.Context, account string, kinds []string, limit int) ([]Task, error) {
	if kinds == nil {
		kinds = []string{}
	}
	body := map[string]any{"account": account, "kinds": kinds, "network": "facebook", "limit": limit}
	var r struct {
		Tasks []struct {
			TaskID   taskID  `json:"task_id"` // current name
			JobID    taskID  `json:"job_id"`  // older servers
			Reward   float64 `json:"reward"`
			Target   string  `json:"target"`
			Detail   string  `json:"detail"`
			Kind     string  `json:"kind"`
			Network  string  `json:"network"`
			OpenURL  string  `json:"open_url"`
			ObjectID string  `json:"object_id"`
		} `json:"tasks"`
	}
	if err := c.do(ctx, http.MethodPost, "/api/tasks/get", body, &r); err != nil {
		return nil, err
	}
	out := make([]Task, 0, len(r.Tasks))
	for _, t := range r.Tasks {
		oid := t.ObjectID
		if oid == "" {
			oid = objectIDFromTarget(t.Target)
		}
		id := string(t.TaskID)
		if id == "" {
			id = string(t.JobID)
		}
		if id == "" {
			continue // cannot be reported, so it is never performed
		}
		out = append(out, Task{JobID: id, Kind: t.Kind, Network: t.Network, Target: t.Target,
			Detail: t.Detail, ObjectID: oid, OpenURL: t.OpenURL, Reward: t.Reward})
	}
	return out, nil
}

// taskID is a task id sent as a JSON string or number ("" when absent).
type taskID string

func (t *taskID) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*t = ""
		return nil
	}
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*t = taskID(strings.TrimSpace(s))
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*t = taskID(n.String())
	return nil
}

// ReportTask reports the outcome of one task (once per task) under the
// task_id field (older servers also accept job_id).
func (c *Client) ReportTask(ctx context.Context, jobID string, success, dead bool) error {
	body := map[string]any{"task_id": jobID, "success": success, "dead": dead}
	return c.do(ctx, http.MethodPost, "/api/tasks/report", body, nil)
}

// AddAccounts registers Facebook UIDs, 1000 per request, and sums the answers.
func (c *Client) AddAccounts(ctx context.Context, uids []string) (AddResult, error) {
	var total AddResult
	for start := 0; start < len(uids); start += addChunk {
		end := min(start+addChunk, len(uids))
		body := map[string]any{"network": "facebook", "accounts": uids[start:end]}
		var r struct {
			Added   int      `json:"added"`
			Already int      `json:"already"`
			Invalid []string `json:"invalid"`
			Frozen  bool     `json:"frozen"`
		}
		if err := c.do(ctx, http.MethodPost, "/api/accounts/add", body, &r); err != nil {
			return total, err
		}
		total.Added += r.Added
		total.Already += r.Already
		total.Invalid = append(total.Invalid, r.Invalid...)
		total.Frozen = total.Frozen || r.Frozen
	}
	return total, nil
}

var (
	reHost    = regexp.MustCompile(`^https?://(?:(?:www|m|web|mobile)\.)?(?:facebook|fb)\.com/`)
	reDigits  = regexp.MustCompile(`^\d+$`)
	reGroupP  = regexp.MustCompile(`^groups/([^/?#]+)/(?:posts|permalink)/([^/?#]+)`)
	reGroupV  = regexp.MustCompile(`^groups/[^/?#]+/videos/([^/?#]+)`)
	reGroup   = regexp.MustCompile(`^groups/([^/?#]+)`)
	rePost    = regexp.MustCompile(`^([^/?#]+)/posts/([^/?#]+)`)
	reVideo   = regexp.MustCompile(`^[^/?#]+/videos/([^/?#]+)`)
	reStory   = regexp.MustCompile(`^permalink\.php\?(.*)$`)
	reProfile = regexp.MustCompile(`^profile\.php\?(.*)$`)
	rePhoto   = regexp.MustCompile(`^photo\.php\?(.*)$`)
	reWatch   = regexp.MustCompile(`^watch/?\?(.*)$`)
	reUnknown = regexp.MustCompile(`^(?:share|reel|watch|stories|events|hashtag)(?:[/?#]|$)`)
	reFirst   = regexp.MustCompile(`^([^/?#]+)`)
)

// objectIDFromTarget derives the Facebook object id from a task target when
// the API did not supply one. An empty result means "unknown form": the
// caller must skip the task rather than guess.
func objectIDFromTarget(target string) string {
	p := reHost.ReplaceAllString(target, "")
	if p == target {
		return "" // not a Facebook URL: nothing to derive
	}
	if m := reGroupP.FindStringSubmatch(p); m != nil {
		if reDigits.MatchString(m[1]) && reDigits.MatchString(m[2]) {
			return m[1] + "_" + m[2]
		}
		return m[2]
	}
	if m := reGroupV.FindStringSubmatch(p); m != nil {
		return m[1]
	}
	if m := reGroup.FindStringSubmatch(p); m != nil {
		return m[1]
	}
	if m := rePost.FindStringSubmatch(p); m != nil {
		if reDigits.MatchString(m[1]) && reDigits.MatchString(m[2]) {
			return m[1] + "_" + m[2]
		}
		return m[2]
	}
	if m := reVideo.FindStringSubmatch(p); m != nil {
		return m[1]
	}
	if m := reStory.FindStringSubmatch(p); m != nil {
		q := queryOf(m[1])
		if q["story_fbid"] != "" && q["id"] != "" {
			return q["id"] + "_" + q["story_fbid"]
		}
		return q["story_fbid"]
	}
	if m := reProfile.FindStringSubmatch(p); m != nil {
		return queryOf(m[1])["id"]
	}
	if m := rePhoto.FindStringSubmatch(p); m != nil {
		return queryOf(m[1])["fbid"]
	}
	if m := reWatch.FindStringSubmatch(p); m != nil {
		return queryOf(m[1])["v"]
	}
	if reUnknown.MatchString(p) {
		return ""
	}
	if m := reFirst.FindStringSubmatch(p); m != nil {
		return m[1]
	}
	return ""
}

func queryOf(s string) map[string]string {
	out := map[string]string{}
	if i := strings.IndexByte(s, '#'); i >= 0 {
		s = s[:i]
	}
	for _, kv := range strings.Split(s, "&") {
		k, v, _ := strings.Cut(kv, "=")
		out[k] = v
	}
	return out
}
