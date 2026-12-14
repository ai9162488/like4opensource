package l4l

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestMeParsesUSDCoin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/me" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		io.WriteString(w, `{"ok":true,"account":{"username":"mike_r","balance":12.48,"currency":"USDCoin"}}`)
	}))
	defer srv.Close()
	p, err := New(srv.URL, "tok").Me(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if p.Username != "mike_r" || p.Balance != 12.48 || p.Currency != "USDCoin" {
		t.Fatalf("got %+v", p)
	}
}

func TestAuthHeaderExact(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if got := r.Header.Get("Authorization"); got != "Bearer tok123" {
			t.Errorf("Authorization = %q", got)
		}
		if _, ok := r.Header["X-Api-Version"]; ok {
			t.Error("X-Api-Version must not be sent")
		}
		if got := r.Header.Values("X-Tool-Version"); len(got) != 1 || got[0] != "like4likes_1" {
			t.Errorf("%s X-Tool-Version = %q", r.URL.Path, got)
		}
		if r.Method == http.MethodPost && r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("Content-Type = %q", r.Header.Get("Content-Type"))
		}
		io.WriteString(w, `{"ok":true,"account":{},"tasks":[]}`)
	}))
	defer srv.Close()
	c := New(srv.URL, "tok123")
	c.Me(context.Background())
	c.FetchTasks(context.Background(), "1", nil, 1)
	c.ReportTask(context.Background(), "j", true, false)
	c.AddAccounts(context.Background(), []string{"1"})
	if calls != 4 {
		t.Fatalf("calls = %d", calls)
	}
}

func TestFetchTasksBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tasks/get" {
			t.Errorf("path %s", r.URL.Path)
		}
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		if b["account"] != "100089441207733" || b["network"] != "facebook" || b["limit"] != float64(1) {
			t.Errorf("body %v", b)
		}
		if !reflect.DeepEqual(b["kinds"], []any{"like", "follow"}) {
			t.Errorf("kinds %v", b["kinds"])
		}
		io.WriteString(w, `{"ok":true,"tasks":[{"job_id":"6720f1c3a9e4b2d815c7a3f0","reward":5,"target":"https://www.facebook.com/page/posts/1","detail":"","kind":"like","network":"facebook"}]}`)
	}))
	defer srv.Close()
	ts, err := New(srv.URL, "t").FetchTasks(context.Background(), "100089441207733", []string{"like", "follow"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 1 || ts[0].JobID != "6720f1c3a9e4b2d815c7a3f0" || ts[0].Reward != 5.0 || ts[0].Kind != "like" {
		t.Fatalf("got %+v", ts)
	}
	if ts[0].ObjectID != "1" { // fallback from target (non-numeric page)
		t.Fatalf("ObjectID = %q", ts[0].ObjectID)
	}
}

func TestFetchTasksKeepsObjectIDAndFloatReward(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"ok":true,"tasks":[{"job_id":"a","reward":2.5,"target":"https://x/y","kind":"follow","network":"facebook","open_url":"https://o","object_id":"1_2"}]}`)
	}))
	defer srv.Close()
	ts, err := New(srv.URL, "t").FetchTasks(context.Background(), "1", nil, 1)
	if err != nil || len(ts) != 1 {
		t.Fatal(err, ts)
	}
	if ts[0].ObjectID != "1_2" || ts[0].OpenURL != "https://o" || ts[0].Reward != 2.5 {
		t.Fatalf("got %+v", ts[0])
	}
}

// like4likes names a task's id task_id; older servers sent job_id. task_id
// wins when both are present, numbers are read as text, and a task without
// an id is dropped (it could never be reported).
func TestFetchTasksTaskID(t *testing.T) {
	cases := []struct {
		name, tasks string
		want        []string
	}{
		{"task_id", `[{"task_id":"t1","kind":"like"}]`, []string{"t1"}},
		{"job_id", `[{"job_id":"j1","kind":"like"}]`, []string{"j1"}},
		{"both", `[{"task_id":"t1","job_id":"j1","kind":"like"}]`, []string{"t1"}},
		{"number", `[{"task_id":6720123456789012345,"kind":"like"}]`, []string{"6720123456789012345"}},
		{"empty task_id", `[{"task_id":"","job_id":"j2","kind":"like"}]`, []string{"j2"}},
		{"no id", `[{"kind":"like"},{"task_id":null,"kind":"like"},{"task_id":"t3","kind":"like"}]`, []string{"t3"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.WriteString(w, `{"ok":true,"tasks":`+c.tasks+`}`)
			}))
			defer srv.Close()
			ts, err := New(srv.URL, "t").FetchTasks(context.Background(), "1", nil, 1)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, x := range ts {
				got = append(got, x.JobID)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("ids %v want %v", got, c.want)
			}
		})
	}
}

// Reports name the task with task_id (an empty id is what got 422 before).
func TestReportSendsTaskID(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tasks/report" {
			t.Errorf("path %s", r.URL.Path)
		}
		json.NewDecoder(r.Body).Decode(&body)
		io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()
	if err := New(srv.URL, "t").ReportTask(context.Background(), "6720f1c3", false, true); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"task_id": "6720f1c3", "success": false, "dead": true}
	if !reflect.DeepEqual(body, want) {
		t.Fatalf("body %v want %v", body, want)
	}
}

func TestErrorCodes(t *testing.T) {
	cases := []struct {
		name   string
		status int
		hdr    string
		body   string
		code   string
		wait   time.Duration
	}{
		{"empty", 200, "", `{"ok":false,"error":"EMPTY","reasons":["no_suitable_jobs"]}`, CodeEmpty, 20 * time.Second},
		{"wait429", 429, "45", `{"ok":false,"error":"WAIT"}`, CodeWait, 45 * time.Second},
		{"wait200", 200, "", `{"ok":false,"error":"WAIT"}`, CodeWait, 30 * time.Second},
		{"busy", 503, "", `{"ok":false,"error":"BUSY"}`, CodeBusy, 60 * time.Second},
		{"denied", 401, "", `{"ok":false,"error":"DENIED"}`, CodeDenied, 0},
		{"badreq", 422, "", `{"ok":false,"error":"BAD_REQUEST"}`, CodeBadRequest, 0},
		{"locked", 200, "", `{"ok":false,"error":"ACCOUNT_LOCKED","reasons":["account_under_review"]}`, CodeAccountLocked, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.hdr != "" {
					w.Header().Set("Retry-After", tc.hdr)
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			_, err := New(srv.URL, "t").FetchTasks(context.Background(), "1", nil, 1)
			var ae *APIError
			if !errors.As(err, &ae) {
				t.Fatalf("err = %v", err)
			}
			if ae.Code != tc.code || ae.Wait() != tc.wait || ae.HTTP != tc.status {
				t.Fatalf("got %+v wait %v", ae, ae.Wait())
			}
			if tc.name == "empty" && !reflect.DeepEqual(ae.Reasons, []string{"no_suitable_jobs"}) {
				t.Fatalf("reasons %v", ae.Reasons)
			}
			if tc.name == "locked" && ae.Reasons[0] != ReasonUnderReview {
				t.Fatalf("reasons %v", ae.Reasons)
			}
		})
	}
}

func TestReportExpired(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		if b["task_id"] != "j1" || b["success"] != true || b["dead"] != false {
			t.Errorf("body %v", b)
		}
		io.WriteString(w, `{"ok":false,"error":"EXPIRED"}`)
	}))
	defer srv.Close()
	err := New(srv.URL, "t").ReportTask(context.Background(), "j1", true, false)
	var ae *APIError
	if !errors.As(err, &ae) || ae.Code != CodeExpired {
		t.Fatalf("err = %v", err)
	}
}

func TestNonJSONIsBusy(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"502html", 502, "<html>bad gateway</html>"},
		{"200html", 200, "<html>hi</html>"},
		{"empty", 200, ""},
		{"500json-no-code", 500, `{"message":"x"}`},
		{"429nocode", 429, "slow down"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			_, err := New(srv.URL, "t").Me(context.Background())
			var ae *APIError
			if !errors.As(err, &ae) || ae.Code != CodeBusy || ae.Wait() != 60*time.Second {
				t.Fatalf("err = %v", err)
			}
		})
	}
	t.Run("timeout", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(300 * time.Millisecond)
		}))
		defer srv.Close()
		c := New(srv.URL, "t")
		c.HTTP.Timeout = 50 * time.Millisecond
		_, err := c.Me(context.Background())
		var ae *APIError
		if !errors.As(err, &ae) || ae.Code != CodeBusy || ae.Wait() != 60*time.Second {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestContextCancelUnwraps(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := New(srv.URL, "t").Me(ctx)
	var ae *APIError
	if !errors.As(err, &ae) || ae.Code != CodeBusy || !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestRetryAfterCapped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "99999")
		w.WriteHeader(429)
		io.WriteString(w, `{"ok":false,"error":"WAIT"}`)
	}))
	defer srv.Close()
	_, err := New(srv.URL, "t").Me(context.Background())
	var ae *APIError
	if !errors.As(err, &ae) || ae.Wait() != 5*time.Minute {
		t.Fatalf("err = %v", err)
	}
}

func TestRetryAfterEdgeValues(t *testing.T) {
	for _, tc := range []struct {
		hdr  string
		want time.Duration
	}{
		{"99999999999", 5 * time.Minute},
		{"9999999999999999999", 30 * time.Second}, // unparseable: default
		{"-5", 30 * time.Second},
		{"0", 30 * time.Second},
		{"45", 45 * time.Second},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", tc.hdr)
			w.WriteHeader(429)
			io.WriteString(w, `{"ok":false,"error":"WAIT"}`)
		}))
		_, err := New(srv.URL, "t").Me(context.Background())
		srv.Close()
		var ae *APIError
		if !errors.As(err, &ae) || ae.Wait() != tc.want {
			t.Errorf("Retry-After %q: err = %v wait %v, want %v", tc.hdr, err, ae.Wait(), tc.want)
		}
	}
}

func TestNewDefaults(t *testing.T) {
	c := New("", "t")
	if c.BaseURL != DefaultBaseURL || c.HTTP.Timeout != 30*time.Second {
		t.Fatalf("%+v", c)
	}
}

func TestAddAccountsChunks(t *testing.T) {
	var n int32
	var sizes []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		var b struct {
			Network  string   `json:"network"`
			Accounts []string `json:"accounts"`
		}
		json.NewDecoder(r.Body).Decode(&b)
		if b.Network != "facebook" {
			t.Errorf("network %q", b.Network)
		}
		sizes = append(sizes, len(b.Accounts))
		fmt.Fprintf(w, `{"ok":true,"added":%d,"already":1,"invalid":["bad%d"],"frozen":%t}`, len(b.Accounts)-1, len(sizes), len(sizes) == 2)
	}))
	defer srv.Close()
	uids := make([]string, 1500)
	for i := range uids {
		uids[i] = fmt.Sprint(100000000000000 + i)
	}
	res, err := New(srv.URL, "t").AddAccounts(context.Background(), uids)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 || !reflect.DeepEqual(sizes, []int{1000, 500}) {
		t.Fatalf("requests %d sizes %v", n, sizes)
	}
	if res.Added != 1498 || res.Already != 2 || len(res.Invalid) != 2 || !res.Frozen {
		t.Fatalf("res %+v", res)
	}
}

func TestAddAccountsEmpty(t *testing.T) {
	res, err := New("http://127.0.0.1:1", "t").AddAccounts(context.Background(), nil)
	if err != nil || res.Added != 0 {
		t.Fatal(res, err)
	}
}

func TestObjectIDFromTarget(t *testing.T) {
	cases := map[string]string{
		"https://www.facebook.com/100012345678902/posts/987654321":   "100012345678902_987654321",
		"https://www.facebook.com/somepage/posts/987654321":          "987654321",
		"https://m.facebook.com/somepage/posts/pfbid02abc":           "pfbid02abc",
		"https://web.facebook.com/permalink.php?story_fbid=55&id=77": "77_55",
		"https://mobile.facebook.com/profile.php?id=1000123":         "1000123",
		"https://www.facebook.com/groups/4242/":                      "4242",
		"https://www.facebook.com/groups/4242/posts/9":               "4242_9",
		"https://www.facebook.com/groups/4242/permalink/9/":          "4242_9",
		"https://www.facebook.com/groups/mygroup/posts/9":            "9",
		"https://www.facebook.com/groups/mygroup/permalink/pfbid1":   "pfbid1",
		"https://www.facebook.com/photo.php?fbid=123&set=a.1":        "123",
		"https://www.facebook.com/somepage/videos/555/":              "555",
		"https://www.facebook.com/groups/4242/videos/888/":           "888",
		"https://www.facebook.com/watch/?v=777":                      "777",
		"https://www.facebook.com/share/p/AbC/":                      "",
		"https://www.facebook.com/reel/99":                           "",
		"https://facebook.com/somepage/posts/5":                      "5",
		"https://fb.com/100012345678902/posts/42":                    "100012345678902_42",
		"https://www.facebook.com/someuser":                          "someuser",
		"https://www.facebook.com/someuser?ref=x":                    "someuser",
		"https://www.facebook.com/":                                  "",
		"":                                                           "",
	}
	for in, want := range cases {
		if got := objectIDFromTarget(in); got != want {
			t.Errorf("objectIDFromTarget(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestToolVersionFollowsGeneration(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("X-Tool-Version"))
		io.WriteString(w, `{"ok":true,"account":{}}`)
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	gen := "like4likes_2"
	c.Generation = func() string { return gen }
	c.Me(context.Background())
	gen = "like4likes_3" // read at each call
	c.Me(context.Background())
	gen = "" // empty falls back to ToolAPI
	c.Me(context.Background())
	c.Generation = nil
	c.Me(context.Background())
	want := []string{"like4likes_2", "like4likes_3", ToolAPI, ToolAPI}
	if strings.Join(seen, ",") != strings.Join(want, ",") {
		t.Fatalf("X-Tool-Version sent %v, want %v", seen, want)
	}
}

func TestAPIErrorCarriesSentGeneration(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"ok":false,"error":"UPDATE_REQUIRED","reasons":["tool_outdated"]}`)
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	c.Generation = func() string { return "like4likes_2" }
	_, err := c.Me(context.Background())
	var ae *APIError
	if !errors.As(err, &ae) || ae.Code != CodeUpdateRequired || ae.Generation != "like4likes_2" {
		t.Fatalf("err = %#v", err)
	}
}
