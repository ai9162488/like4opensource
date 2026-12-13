package fb

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"like4likes-tool/internal/netx"
)

// Test tokens: the first prefix is one whose Graph replies are trusted
// as-is, the second always falls back to GraphQL.
const (
	trustedTestToken = "EAAAAUtesttoken"
	otherTestToken   = "EAAGtesttoken"
	testActor        = "100099999"
)

// actionSession is a test session with instant retries and a known UID.
func actionSession(kind LoginKind, secret string, h Hosts) *Session {
	s := newTestSession(kind, secret, h)
	s.pause = func(ctx context.Context, d time.Duration) error { return ctx.Err() }
	if kind == LoginToken {
		s.UID = testActor
	}
	return s
}

// graphQLVars decodes the "variables" parameter of a token GraphQL call.
func graphQLVars(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	raw := r.URL.Query().Get("variables")
	if raw == "" {
		if err := r.ParseForm(); err == nil {
			raw = r.PostForm.Get("variables")
		}
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatalf("variables %q: %v", raw, err)
	}
	return v
}

func isGraphQL(r *http.Request) bool {
	return r.URL.Path == "/graphql" || r.URL.Path == "/api/graphql/"
}

func TestPerformFollowToken(t *testing.T) {
	for _, tok := range []string{trustedTestToken, otherTestToken} {
		f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && r.URL.Path == "/100012345/subscribers" {
				io.WriteString(w, "true")
				return
			}
			http.Error(w, "unexpected", http.StatusTeapot)
		})
		s := actionSession(LoginToken, tok, f.hosts())
		got := s.Perform(context.Background(), "follow", "100012345", "")
		if got.Outcome != Done {
			t.Fatalf("%s: %+v", tok, got)
		}
		reqs := f.requests()
		if len(reqs) != 1 {
			t.Fatalf("%s: %d requests", tok, len(reqs))
		}
		if a := reqs[0].Header.Get("Authorization"); a != "OAuth "+tok {
			t.Fatalf("auth header %q", a)
		}
		if strings.Contains(reqs[0].URL.RawQuery, tok) {
			t.Fatal("token leaked into URL")
		}
	}
}

func TestPerformLikePageIsFollow(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/200012345/subscribers" {
			io.WriteString(w, `{"success":true}`)
			return
		}
		http.Error(w, "unexpected", http.StatusTeapot)
	})
	s := actionSession(LoginToken, otherTestToken, f.hosts())
	if got := s.Perform(context.Background(), "like_page", "200012345", ""); got.Outcome != Done {
		t.Fatalf("%+v", got)
	}
}

func TestFollowTokenFallsBackToGraphQL(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		if isGraphQL(r) {
			io.WriteString(w, `{"data":{"actor_subscribe":{"subscribee":{"id":"100012345","subscribe_status":"IS_SUBSCRIBED"}}}}`)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":{"message":"(#3) Application does not have the capability","code":3}}`)
	})
	s := actionSession(LoginToken, otherTestToken, f.hosts())
	if got := s.Subscribe(context.Background(), "100012345"); got.Outcome != Done {
		t.Fatalf("%+v", got)
	}
	reqs := f.requests()
	if len(reqs) != 2 || !isGraphQL(reqs[1]) {
		t.Fatalf("requests %d", len(reqs))
	}
	q := reqs[1].URL.Query()
	if q.Get("fb_api_req_friendly_name") != "CometUserFollowMutation" || q.Get("doc_id") != "8959345304089984" {
		t.Fatalf("graphql query %v", q)
	}
	in := graphQLVars(t, reqs[1])["input"].(map[string]any)
	if in["subscribee_id"] != "100012345" || in["actor_id"] != testActor {
		t.Fatalf("input %v", in)
	}
}

func TestPerformReactFallsBackToGraphQL(t *testing.T) {
	var gql *http.Request
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		if isGraphQL(r) {
			gql = r
			io.WriteString(w, `{"data":{"feedback_react":{"feedback":{"can_viewer_react":true}}}}`)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/123_456/reactions" && r.URL.Query().Get("type") == "LOVE" {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":{"message":"(#200) Permissions error","type":"OAuthException","code":200}}`)
			return
		}
		http.Error(w, "unexpected", http.StatusTeapot)
	})
	s := actionSession(LoginToken, otherTestToken, f.hosts())
	got := s.Perform(context.Background(), "love", "123_456", "")
	if got.Outcome != Done {
		t.Fatalf("%+v", got)
	}
	if gql == nil {
		t.Fatal("no GraphQL request")
	}
	q := gql.URL.Query()
	if q.Get("fb_api_req_friendly_name") != "ViewerReactionsMutation" || q.Get("doc_id") != "6880473321999695" {
		t.Fatalf("graphql query %v", q)
	}
	in := graphQLVars(t, gql)["input"].(map[string]any)
	want := base64.StdEncoding.EncodeToString([]byte("feedback:456"))
	if in["feedback_id"] != want {
		t.Fatalf("feedback_id %v want %s", in["feedback_id"], want)
	}
	if in["feedback_reaction_id"] != "1678524932434102" || in["actor_id"] != testActor {
		t.Fatalf("input %v", in)
	}
}

func TestReactTrustedTokenKeepsGraphReply(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		if isGraphQL(r) {
			t.Error("trusted token must not fall back to GraphQL")
		}
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":{"message":"(#200) Permissions error","code":200}}`)
	})
	s := actionSession(LoginToken, trustedTestToken, f.hosts())
	if got := s.React(context.Background(), "123_456", "like"); got.Outcome != Failed {
		t.Fatalf("%+v", got)
	}
}

func TestReactCommentVersionRetry(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v3.2/123_456/reactions" {
			io.WriteString(w, `{"success":true}`)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":{"message":"Reacting to comments requires version v3.2 or higher","code":100}}`)
	})
	s := actionSession(LoginToken, trustedTestToken, f.hosts())
	if got := s.React(context.Background(), "123_456", "like"); got.Outcome != Done {
		t.Fatalf("%+v", got)
	}
}

func TestPerformCareUsesReactionID(t *testing.T) {
	t.Run("token", func(t *testing.T) {
		var gql *http.Request
		f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
			if isGraphQL(r) {
				gql = r
				io.WriteString(w, `{"data":{"feedback_react":{"feedback":{"can_viewer_react":true}}}}`)
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":{"message":"(#100) param type must be one of {NONE, LIKE, LOVE, WOW, HAHA, SAD, ANGRY}","code":100}}`)
		})
		s := actionSession(LoginToken, trustedTestToken, f.hosts())
		if got := s.Perform(context.Background(), "care", "123_456", ""); got.Outcome != Done {
			t.Fatalf("%+v", got)
		}
		if gql == nil || !strings.Contains(gql.URL.Query().Get("variables"), "613557422527858") {
			t.Fatal("care reaction id not sent")
		}
	})
	t.Run("cookie", func(t *testing.T) {
		var body string
		f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/help/":
				io.WriteString(w, `<input name="fb_dtsg" value="DTSG1" />`)
			case isGraphQL(r):
				b, _ := io.ReadAll(r.Body)
				body = string(b)
				io.WriteString(w, `{"data":{"feedback_react":{"feedback":{"viewer_feedback_reaction_info":{"id":"613557422527858"}}}}}`)
			default:
				http.Error(w, "unexpected", http.StatusTeapot)
			}
		})
		s := actionSession(LoginCookie, "c_user=100088888; xs=1", f.hosts())
		if got := s.Perform(context.Background(), "care", "456", ""); got.Outcome != Done {
			t.Fatalf("%+v", got)
		}
		form, _ := url.ParseQuery(body)
		if !strings.Contains(form.Get("variables"), "613557422527858") {
			t.Fatalf("care reaction id not sent: %q", body)
		}
		if form.Get("fb_dtsg") != "DTSG1" || form.Get("av") != "100088888" || form.Get("doc_id") != "6880473321999695" {
			t.Fatalf("form %v", form)
		}
		if form.Get("fb_api_req_friendly_name") != "CometUFIFeedbackReactMutation" {
			t.Fatalf("friendly name %q", form.Get("fb_api_req_friendly_name"))
		}
	})
}

func TestPerformReactResolvesStoryID(t *testing.T) {
	var reacts []string
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/reactions"):
			reacts = append(reacts, r.URL.Path)
			if r.URL.Path == "/111_222/reactions" {
				io.WriteString(w, `{"success":true}`)
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":{"message":"Unsupported post request. Object with ID '222' does not exist","code":100}}`)
		case r.URL.Path == "/222" && r.URL.Query().Get("fields") == "id,from{id}":
			io.WriteString(w, `{"id":"111_222"}`)
		case r.URL.Path == "/222":
			io.WriteString(w, "<html>post</html>")
		default:
			http.Error(w, "unexpected", http.StatusTeapot)
		}
	})
	s := actionSession(LoginToken, trustedTestToken, f.hosts())
	got := s.Perform(context.Background(), "like", "222", "")
	if got.Outcome != Done {
		t.Fatalf("%+v", got)
	}
	if !reflect.DeepEqual(reacts, []string{"/222/reactions", "/111_222/reactions"}) {
		t.Fatalf("reactions %v", reacts)
	}
}

func TestResolveStoryIDFromOwner(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("fields") == "id,from{id}" {
			io.WriteString(w, `{"id":"222","from":{"id":"333"}}`)
			return
		}
		io.WriteString(w, "<html></html>")
	})
	s := actionSession(LoginToken, trustedTestToken, f.hosts())
	got, err := s.resolveStoryID(context.Background(), "222")
	if err != nil || got != "333_222" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestResolveStoryIDFromGroupLink(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/222" {
			if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
				t.Error("link lookup must be anonymous")
			}
			http.Redirect(w, r, "/groups/777/posts/222/", http.StatusFound)
			return
		}
		io.WriteString(w, "<html></html>")
	})
	s := actionSession(LoginToken, trustedTestToken, f.hosts())
	got, err := s.resolveStoryID(context.Background(), "222")
	if err != nil || got != "777_222" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestCommentOnUIDIsTargetGone(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("no request expected")
	})
	s := actionSession(LoginToken, trustedTestToken, f.hosts())
	for _, kind := range []string{"commentfb", "share"} {
		got := s.Perform(context.Background(), kind, "100012345678901", "hello")
		if got.Outcome != TargetGone || got.Note != "post id is uid" {
			t.Fatalf("%s: %+v", kind, got)
		}
	}
}

func TestIsProfileID(t *testing.T) {
	for _, c := range []struct {
		id   string
		want bool
	}{
		{"100012345678901", true},     // 15 digits starting 1000
		{"100012345678", false},       // 1000 prefix, wrong length
		{"61550000000001", true},      // 14 digits starting 615
		{"6155000000000", false},      // 615 prefix, 13 digits
		{"1234567890", true},          // 10 digits
		{"0123456789", false},         // 10 digits starting 0
		{"3123456789", false},         // 10 digits starting 3
		{"123456789", true},           // under 10 digits
		{"4", true},                   // under 10 digits
		{"1234567890123456", false},   // bare post id
		{"987654321098765432", false}, // bare post id
		{"12345678901", false},        // 11 digits
		{"123_456", false},            // composite post id
		{"pfbid02abc", false},         // not numeric
		{"+12345", false},             // sign is not a digit
		{"", false},
	} {
		if got := isProfileID(c.id); got != c.want {
			t.Errorf("isProfileID(%q) = %v, want %v", c.id, got, c.want)
		}
	}
}

func TestCommentOnBarePostIDIsTried(t *testing.T) {
	var calls atomic.Int32
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.WriteString(w, `{"id":"1234567890123456_1"}`)
	})
	s := actionSession(LoginToken, trustedTestToken, f.hosts())
	for _, kind := range []string{"commentfb", "share"} {
		if got := s.Perform(context.Background(), kind, "1234567890123456", "hello"); got.Outcome != Done {
			t.Fatalf("%s: %+v", kind, got)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("%d calls", calls.Load())
	}
}

func TestPerformComment(t *testing.T) {
	for _, c := range []struct {
		reply string
		want  Outcome
	}{
		{`{"id":"123_456_789"}`, Done},
		{`{"error":{"message":"Please reduce the amount of data you're asking for, then retry your request","code":1}}`, Done},
		{`{"error":{"message":"The active admin of the current profile is in a blocking checkpoint","code":368}}`, Done},
		{`{"error":{"message":"Object with ID '1_2' does not exist","code":100}}`, TargetGone},
	} {
		var calls atomic.Int32
		f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.URL.Path != "/123_456/comments" || r.URL.Query().Get("method") != "post" || r.URL.Query().Get("message") != "nice post & more" {
				t.Errorf("unexpected %s", r.URL)
			}
			io.WriteString(w, c.reply)
		})
		s := actionSession(LoginToken, trustedTestToken, f.hosts())
		if got := s.Perform(context.Background(), "commentfb", "123_456", "nice post & more"); got.Outcome != c.want {
			t.Fatalf("%s: %+v", c.reply, got)
		}
		if calls.Load() != 1 {
			t.Fatalf("%s: %d calls", c.reply, calls.Load())
		}
	}
}

func TestPerformShareRetriesWithoutPrivacy(t *testing.T) {
	var privacies []string
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/me/feed" || q.Get("link") != "https://www.facebook.com/123_456" || q.Get("method") != "post" {
			t.Errorf("unexpected %s", r.URL)
		}
		privacies = append(privacies, q.Get("privacy"))
		if q.Get("privacy") != "" {
			io.WriteString(w, `{"error":{"message":"Posts where the actor is a page cannot also include privacy","code":100}}`)
			return
		}
		io.WriteString(w, `{"id":"999_1"}`)
	})
	s := actionSession(LoginToken, trustedTestToken, f.hosts())
	if got := s.Perform(context.Background(), "share", "123_456", ""); got.Outcome != Done {
		t.Fatalf("%+v", got)
	}
	if !reflect.DeepEqual(privacies, []string{`{"value":"EVERYONE"}`, ""}) {
		t.Fatalf("privacy %q", privacies)
	}
}

func TestPerformJoinGroupToken(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		if isGraphQL(r) {
			in := graphQLVars(t, r)["input"].(map[string]any)
			if in["group_id"] != "555" || in["actor_id"] != testActor {
				t.Errorf("input %v", in)
			}
			io.WriteString(w, `{"data":{"group_request_to_join":{"group":{"id":"555"}}}}`)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/555/members" || r.URL.Query().Get("member") != testActor {
			t.Errorf("unexpected %s", r.URL)
		}
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":{"message":"(#3) Application does not have the capability","code":3}}`)
	})
	s := actionSession(LoginToken, otherTestToken, f.hosts())
	if got := s.Perform(context.Background(), "join_group", "555", ""); got.Outcome != Done {
		t.Fatalf("%+v", got)
	}
	if n := len(f.requests()); n != 2 {
		t.Fatalf("%d requests", n)
	}
}

func TestReduceDataRetriesTenTimes(t *testing.T) {
	const reduce = `{"error":{"message":"Please reduce the amount of data you're asking for, then retry your request","code":1}}`
	for _, c := range []struct {
		reduces int
		want    Outcome
	}{
		{9, Done},
		{50, Failed},
	} {
		var calls atomic.Int32
		f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
			if int(calls.Add(1)) <= c.reduces {
				w.WriteHeader(http.StatusInternalServerError)
				io.WriteString(w, reduce)
				return
			}
			io.WriteString(w, "true")
		})
		s := actionSession(LoginToken, trustedTestToken, f.hosts())
		var waits []time.Duration
		s.pause = func(ctx context.Context, d time.Duration) error {
			waits = append(waits, d)
			return nil
		}
		got := s.Perform(context.Background(), "follow", "100012345", "")
		if got.Outcome != c.want {
			t.Fatalf("reduces=%d: %+v", c.reduces, got)
		}
		if calls.Load() != 10 {
			t.Fatalf("reduces=%d: %d attempts", c.reduces, calls.Load())
		}
		if len(waits) != 9 || waits[0] != time.Second || waits[8] != 9*time.Second {
			t.Fatalf("waits %v", waits)
		}
	}
}

// countingTransport counts round trips before delegating.
type countingTransport struct {
	n    atomic.Int32
	next http.RoundTripper
}

func (c *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.n.Add(1)
	return c.next.RoundTrip(r)
}

func TestNetFailAfterThree(t *testing.T) {
	dead := httptest.NewServer(http.NotFoundHandler())
	h := Hosts{Graph: dead.URL, GraphBeta: dead.URL, WWW: dead.URL, Mobile: dead.URL}
	dead.Close()
	for _, tok := range []string{trustedTestToken, otherTestToken} {
		s := actionSession(LoginToken, tok, h)
		ct := &countingTransport{next: http.DefaultTransport}
		s.HTTP = &http.Client{Transport: ct, Timeout: 5 * time.Second}
		got := s.Perform(context.Background(), "follow", "100012345", "")
		if got.Outcome != NetFail {
			t.Fatalf("%s: %+v", tok, got)
		}
		if n := ct.n.Load(); n != 3 {
			t.Fatalf("%s: %d attempts", tok, n)
		}
	}
}

func TestPerformCancelledContext(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "true")
	})
	s := actionSession(LoginToken, trustedTestToken, f.hosts())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := s.Perform(ctx, "follow", "100012345", ""); got.Outcome == Done || got.Outcome == NetFail {
		t.Fatalf("%+v", got)
	}
}

func TestAutomationNotice(t *testing.T) {
	const notice = `{"error":{"message":"You cannot access the app till you log in. https://www.facebook.com/help/601051028565049","code":368}}`
	for _, c := range []struct {
		name      string
		dismissed string
		second    string
		want      Outcome
	}{
		{"dismissed", `{"data":{},"success":true}`, "true", Done},
		{"dismiss fails", `{"errors":[{"message":"no"}]}`, "true", LoginDead},
		{"notice again", `{"data":{},"success":true}`, notice, LoginDead},
	} {
		t.Run(c.name, func(t *testing.T) {
			var follows, dismissals atomic.Int32
			f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
				if isGraphQL(r) {
					q := r.URL.Query()
					if q.Get("fb_api_req_friendly_name") != "FBScrapingWarningMutation" || q.Get("doc_id") != "6339492849481770" {
						t.Errorf("unexpected graphql %v", q)
					}
					dismissals.Add(1)
					io.WriteString(w, c.dismissed)
					return
				}
				if follows.Add(1) == 1 {
					io.WriteString(w, notice)
					return
				}
				io.WriteString(w, c.second)
			})
			s := actionSession(LoginToken, trustedTestToken, f.hosts())
			if got := s.Perform(context.Background(), "follow", "100012345", ""); got.Outcome != c.want {
				t.Fatalf("%+v", got)
			}
			if dismissals.Load() != 1 {
				t.Fatalf("%d dismissals", dismissals.Load())
			}
		})
	}
}

func TestAutomationNoticeCookie(t *testing.T) {
	var dismissals atomic.Int32
	var pageHits atomic.Int32
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/help/":
			io.WriteString(w, `<input name="fb_dtsg" value="DTSG1" />`)
		case r.URL.Path == "/groups/555/about":
			if pageHits.Add(1) == 1 {
				http.Redirect(w, r, "/checkpoint/601051028565049/", http.StatusFound)
				return
			}
			io.WriteString(w, `<html>"DTSGInitialData",[],{"token":"DTSG2"}</html>`)
		case r.URL.Path == "/checkpoint/601051028565049/":
			io.WriteString(w, "<html>notice</html>")
		case isGraphQL(r):
			r.ParseForm()
			switch r.PostForm.Get("fb_api_req_friendly_name") {
			case "FBScrapingWarningMutation":
				dismissals.Add(1)
				if r.Header.Get("X-Fb-Friendly-Name") != "FBScrapingWarningMutation" {
					t.Error("friendly name header missing")
				}
				io.WriteString(w, `{"data":{},"success":true}`)
			case "GroupCometJoinForumMutation":
				if r.PostForm.Get("fb_dtsg") != "DTSG2" {
					t.Errorf("dtsg %q", r.PostForm.Get("fb_dtsg"))
				}
				io.WriteString(w, `{"data":{"group_request_to_join":{"group":{"id":"555","groups_tab":{},"group_member_profiles":{"count":12}}}}}`)
			default:
				t.Errorf("unexpected mutation %q", r.PostForm.Get("fb_api_req_friendly_name"))
			}
		default:
			http.Error(w, "unexpected", http.StatusTeapot)
		}
	})
	s := actionSession(LoginCookie, "c_user=100088888; xs=1", f.hosts())
	if got := s.Perform(context.Background(), "join_group", "555", ""); got.Outcome != Done {
		t.Fatalf("%+v", got)
	}
	if dismissals.Load() != 1 || pageHits.Load() != 2 {
		t.Fatalf("dismissals %d page hits %d", dismissals.Load(), pageHits.Load())
	}
}

func TestCookieFollow(t *testing.T) {
	for _, c := range []struct {
		name   string
		cookie string
		reply  string
		want   Outcome
		actor  string
	}{
		{"user", "c_user=100088888; xs=1", `{"data":{"actor_subscribe":{"subscribee":{"__typename":"User","subscribe_status":"IS_SUBSCRIBED"}}}}`, Done, "100088888"},
		{"page as actor", "c_user=100088888; i_user=61550000000001; xs=1", `{"data":{"actor_subscribe":{"subscribee":{"__typename":"Page","id":"1"}}}}`, Done, "61550000000001"},
		{"blocked", "c_user=100088888", `{"errors":[{"help":"/help/contact/571927962827151"}]}`, Blocked, "100088888"},
		{"checkpoint", "c_user=100088888", `{"errors":[{"uri":"/checkpoint/1501092823525282/"}]}`, LoginDead, "100088888"},
		{"not logged in", "c_user=100088888", `{"error":1357001,"isNotCritical":1}`, LoginDead, "100088888"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/help/":
					io.WriteString(w, `<input name="fb_dtsg" value="DTSG1" />`)
				case isGraphQL(r):
					r.ParseForm()
					if r.Header.Get("Cookie") != c.cookie {
						t.Errorf("cookie %q", r.Header.Get("Cookie"))
					}
					if r.PostForm.Get("av") != c.actor || r.PostForm.Get("doc_id") != "6261418267245544" {
						t.Errorf("form %v", r.PostForm)
					}
					in := graphQLVars(t, r)["input"].(map[string]any)
					if in["subscribee_id"] != "100012345" || in["actor_id"] != c.actor {
						t.Errorf("input %v", in)
					}
					io.WriteString(w, c.reply)
				default:
					http.Error(w, "unexpected", http.StatusTeapot)
				}
			})
			s := actionSession(LoginCookie, c.cookie, f.hosts())
			if got := s.Perform(context.Background(), "follow", "100012345", ""); got.Outcome != c.want {
				t.Fatalf("%+v", got)
			}
		})
	}
}

func TestCookieFollowByUsername(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/some.name":
			io.WriteString(w, `<html>"owning_profile_id":"100077777" "DTSGInitialData",[],{"token":"DTSG2"}</html>`)
		case isGraphQL(r):
			r.ParseForm()
			in := graphQLVars(t, r)["input"].(map[string]any)
			if in["subscribee_id"] != "100077777" || r.PostForm.Get("fb_dtsg") != "DTSG2" {
				t.Errorf("input %v dtsg %q", in, r.PostForm.Get("fb_dtsg"))
			}
			io.WriteString(w, `{"data":{"actor_subscribe":{"subscribee":{"__typename":"User","subscribe_status":"IS_SUBSCRIBED"}}}}`)
		default:
			http.Error(w, "unexpected", http.StatusTeapot)
		}
	})
	s := actionSession(LoginCookie, "c_user=100088888", f.hosts())
	if got := s.Subscribe(context.Background(), "some.name"); got.Outcome != Done {
		t.Fatalf("%+v", got)
	}
}

func TestCookieRecommendPage(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/mypage/about":
			io.WriteString(w, `<html>"subscribe_status":"CAN_SUBSCRIBE","delegate_page_id":"300011112222" "DTSGInitialData",[],{"token":"DTSG2"}</html>`)
		case isGraphQL(r):
			r.ParseForm()
			if r.PostForm.Get("doc_id") != "7487132981401217" || r.PostForm.Get("fb_api_req_friendly_name") != "ComposerStoryCreateMutation" {
				t.Errorf("form %v", r.PostForm)
			}
			v := graphQLVars(t, r)
			in := v["input"].(map[string]any)
			rec := in["page_recommendation"].(map[string]any)
			msg := in["message"].(map[string]any)
			if rec["page_id"] != "300011112222" || rec["rec_type"] != "POSITIVE" || msg["text"] != `Great "page" & staff` {
				t.Errorf("input %v", in)
			}
			io.WriteString(w, `{"data":{"story_create":{"story_id":"UzpfSTE6MjozOjQ="}}}`)
		default:
			http.Error(w, "unexpected", http.StatusTeapot)
		}
	})
	s := actionSession(LoginCookie, "c_user=100088888", f.hosts())
	if got := s.Perform(context.Background(), "review_page", "mypage", `Great "page" & staff`); got.Outcome != Done {
		t.Fatalf("%+v", got)
	}
}

func TestCookieJoinGroupAlreadyMember(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/groups/555/about" {
			io.WriteString(w, `<html>unfollow_or_leave_group_menu_item_text</html>`)
			return
		}
		t.Errorf("unexpected %s", r.URL)
	})
	s := actionSession(LoginCookie, "c_user=100088888", f.hosts())
	got := s.Perform(context.Background(), "join_group", "555", "")
	if got.Outcome != Failed || got.Note != "already a member" {
		t.Fatalf("%+v", got)
	}
}

func TestCookieLoginPageIsDead(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/groups/555/about" {
			http.Redirect(w, r, "/login/?next=x", http.StatusFound)
			return
		}
		io.WriteString(w, "<html>login</html>")
	})
	s := actionSession(LoginCookie, "c_user=100088888", f.hosts())
	if got := s.Perform(context.Background(), "join_group", "555", ""); got.Outcome != LoginDead {
		t.Fatalf("%+v", got)
	}
}

func TestSupports(t *testing.T) {
	for _, c := range []struct {
		kind   LoginKind
		isPage bool
		want   []string
	}{
		{LoginToken, false, []string{"follow", "like_page", "like", "love", "care", "haha", "wow", "sad", "angry", "commentfb", "share", "join_group"}},
		{LoginToken, true, []string{"follow", "like_page", "like", "love", "care", "haha", "wow", "sad", "angry", "share", "join_group"}},
		{LoginCookie, false, []string{"follow", "like_page", "like", "love", "care", "haha", "wow", "sad", "angry", "join_group", "review_page"}},
		{LoginCookie, true, []string{"follow", "like_page", "like", "love", "care", "haha", "wow", "sad", "angry", "join_group", "review_page"}},
	} {
		got := Supports(c.kind, c.isPage)
		if !reflect.DeepEqual(got, c.want) {
			t.Fatalf("%s page=%v: %v", c.kind, c.isPage, got)
		}
		// Callers may change the slice; the next call must not see it.
		got[0] = "x"
		if Supports(c.kind, c.isPage)[0] != "follow" {
			t.Fatal("Supports returned shared storage")
		}
	}
}

func TestUnsupportedKind(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("no request expected, got %s", r.URL)
	})
	tok := actionSession(LoginToken, trustedTestToken, f.hosts())
	ck := actionSession(LoginCookie, "c_user=100088888", f.hosts())
	for _, c := range []struct {
		s    *Session
		kind string
	}{
		{tok, "watch_video"},
		{tok, "review_page"},
		{ck, "commentfb"},
		{ck, "share"},
		{ck, ""},
	} {
		got := c.s.Perform(context.Background(), c.kind, "123_456", "x")
		if got != (Result{Failed, "unsupported"}) {
			t.Fatalf("%s/%s: %+v", c.s.Kind, c.kind, got)
		}
	}
}

// dropAfterRead reads the request body, then closes the connection without
// answering: Facebook may have acted, the client only sees EOF.
func dropAfterRead(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	_, _ = io.ReadAll(r.Body)
	hj, ok := w.(http.Hijacker)
	if !ok {
		t.Fatal("no hijacker")
	}
	conn, _, err := hj.Hijack()
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
}

func TestPublishingNotRetriedAfterSend(t *testing.T) {
	for _, kind := range []string{"commentfb", "share"} {
		var calls atomic.Int32
		f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			dropAfterRead(t, w, r)
		})
		s := actionSession(LoginToken, trustedTestToken, f.hosts())
		if got := s.Perform(context.Background(), kind, "123_456", "hello"); got.Outcome != NetFail {
			t.Fatalf("%s: %+v", kind, got)
		}
		if calls.Load() != 1 {
			t.Fatalf("%s: %d requests", kind, calls.Load())
		}
	}
}

func TestPublishingTimeoutNotRetried(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.ReadAll(r.Body)
		<-release
	})
	defer close(release)
	s := actionSession(LoginToken, trustedTestToken, f.hosts())
	s.HTTP = &http.Client{Timeout: 200 * time.Millisecond}
	if got := s.Perform(context.Background(), "commentfb", "123_456", "hello"); got.Outcome != NetFail {
		t.Fatalf("%+v", got)
	}
	if calls.Load() != 1 {
		t.Fatalf("%d requests", calls.Load())
	}
}

func TestPublishingRetriedWhenNothingSent(t *testing.T) {
	dead := httptest.NewServer(http.NotFoundHandler())
	h := Hosts{Graph: dead.URL, GraphBeta: dead.URL, WWW: dead.URL, Mobile: dead.URL}
	dead.Close()
	s := actionSession(LoginToken, trustedTestToken, h)
	ct := &countingTransport{next: http.DefaultTransport}
	s.HTTP = &http.Client{Transport: ct, Timeout: 5 * time.Second}
	if got := s.Perform(context.Background(), "commentfb", "123_456", "hello"); got.Outcome != NetFail {
		t.Fatalf("%+v", got)
	}
	if n := ct.n.Load(); n != 3 {
		t.Fatalf("%d attempts", n)
	}
}

func TestFailedBeforeSend(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{&netx.ProxyError{Status: 407}, true},
		{&url.Error{Op: "Post", URL: "x", Err: &net.OpError{Op: "dial", Err: errors.New("refused")}}, true},
		{&net.DNSError{Err: "no such host", Name: "x"}, true},
		{&url.Error{Op: "Post", URL: "x", Err: &net.OpError{Op: "proxyconnect", Err: &net.OpError{Op: "dial", Err: errors.New("refused")}}}, true},
		{&net.OpError{Op: "proxyconnect", Err: errors.New("timeout")}, true},
		{&net.OpError{Op: "socks connect", Err: errors.New("general failure")}, true},
		{&net.OpError{Op: "read", Err: &net.OpError{Op: "write", Err: errors.New("reset")}}, false},
		{&net.OpError{Op: "read", Err: errors.New("reset")}, false},
		{io.EOF, false},
		{context.DeadlineExceeded, false},
	} {
		if got := failedBeforeSend(c.err); got != c.want {
			t.Errorf("%v: %v", c.err, got)
		}
	}
}

func TestShareReduceDataIsFinal(t *testing.T) {
	var calls atomic.Int32
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.WriteString(w, `{"error":{"message":"Please reduce the amount of data you're asking for, then retry your request","code":1}}`)
	})
	s := actionSession(LoginToken, trustedTestToken, f.hosts())
	if got := s.Perform(context.Background(), "share", "123_456", ""); got.Outcome != Failed {
		t.Fatalf("%+v", got)
	}
	if calls.Load() != 1 {
		t.Fatalf("%d requests", calls.Load())
	}
}

func TestReviewWriteDropNotRetried(t *testing.T) {
	var writes, pages atomic.Int32
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/300011112222/about":
			// The page load fails once before anything is written.
			if pages.Add(1) == 1 {
				dropAfterRead(t, w, r)
				return
			}
			io.WriteString(w, `<html>"DTSGInitialData",[],{"token":"DTSG2"}</html>`)
		case isGraphQL(r):
			writes.Add(1)
			dropAfterRead(t, w, r)
		default:
			http.Error(w, "unexpected", http.StatusTeapot)
		}
	})
	s := actionSession(LoginCookie, "c_user=100088888", f.hosts())
	if got := s.Perform(context.Background(), "review_page", "300011112222", "good"); got.Outcome != NetFail {
		t.Fatalf("%+v", got)
	}
	if pages.Load() != 2 || writes.Load() != 1 {
		t.Fatalf("pages %d writes %d", pages.Load(), writes.Load())
	}
}

func TestAutomationNoticeDismissalProblems(t *testing.T) {
	const notice = `{"error":{"message":"see https://www.facebook.com/help/601051028565049","code":368}}`
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
			if isGraphQL(r) {
				cancel()
				<-r.Context().Done()
				return
			}
			io.WriteString(w, notice)
		})
		s := actionSession(LoginToken, trustedTestToken, f.hosts())
		if got := s.Perform(ctx, "follow", "100012345", ""); got != (Result{Failed, "cancelled"}) {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("network", func(t *testing.T) {
		f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
			if isGraphQL(r) {
				dropAfterRead(t, w, r)
				return
			}
			io.WriteString(w, notice)
		})
		s := actionSession(LoginToken, trustedTestToken, f.hosts())
		if got := s.Perform(context.Background(), "follow", "100012345", ""); got.Outcome != NetFail {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("cookie form token network", func(t *testing.T) {
		f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/groups/555/about":
				http.Redirect(w, r, "/notice/601051028565049/", http.StatusFound)
			case "/notice/601051028565049/":
				io.WriteString(w, "<html>notice</html>")
			default: // form token pages
				dropAfterRead(t, w, r)
			}
		})
		s := actionSession(LoginCookie, "c_user=100088888", f.hosts())
		if got := s.Perform(context.Background(), "join_group", "555", ""); got.Outcome != NetFail {
			t.Fatalf("%+v", got)
		}
	})
}

func TestResolveStoryIDNeverSendsTokenToWWW(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("fields") == "id,from{id}" {
			io.WriteString(w, `{"error":{"message":"Insufficient permission to view the target","code":10}}`)
			return
		}
		if r.Header.Get("Authorization") != "" {
			t.Errorf("OAuth header sent to %s", r.URL.Path)
		}
		io.WriteString(w, "<html></html>")
	})
	s := actionSession(LoginToken, trustedTestToken, f.hosts())
	s.Cookie = "c_user=100088888; xs=1"
	if _, err := s.resolveStoryID(context.Background(), "222"); err == nil {
		t.Fatal("expected no story id")
	}
	var cookieLookups int
	for _, r := range f.requests() {
		// www lookups (no OAuth header); the Graph request also carries the
		// session cookie, as every token request with a cookie does.
		if r.URL.Path == "/222" && r.Header.Get("Authorization") == "" && r.Header.Get("Cookie") == s.Cookie {
			cookieLookups++
		}
	}
	if cookieLookups != 1 {
		t.Fatalf("cookie lookups %d", cookieLookups)
	}
}

// closedPort returns a local port with nothing listening on it.
func closedPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	return port
}

func TestPublishingRetriedWhenProxyRefuses(t *testing.T) {
	for _, scheme := range []string{"http", "socks5"} {
		t.Run(scheme, func(t *testing.T) {
			f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("request reached Facebook: %s", r.URL.Path)
			})
			hc := netx.NewClient(netx.ProxySpec{Scheme: scheme, Host: "127.0.0.1", Port: closedPort(t)}, 5*time.Second)
			ct := &countingTransport{next: hc.Transport}
			hc.Transport = ct
			s := actionSession(LoginToken, trustedTestToken, f.hosts())
			s.HTTP = hc
			if got := s.Perform(context.Background(), "commentfb", "123_456", "hello"); got.Outcome != NetFail {
				t.Fatalf("%+v", got)
			}
			if n := ct.n.Load(); n != 3 {
				t.Fatalf("%d attempts", n)
			}
		})
	}
}
