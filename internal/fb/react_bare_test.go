package fb

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// Replies seen in a real run for a bare post id with a session-bound token.
const (
	barePost  = "1234567890123456"
	postOwner = "100012340000001"
)

var (
	graphGoneReply = `{"error":{"message":"Unsupported post request. Object with ID '` + barePost +
		`' does not exist, cannot be loaded due to missing permissions, or does not support this operation. ` +
		`Please read the Graph API documentation at https://developers.facebook.com/docs/graph-api",` +
		`"type":"GraphMethodException","code":100,"error_subcode":33,"fbtrace_id":"Atest"}}`
	graphQLIncorrectQuery = `{"data":{"feedback_react":null},"errors":[{"message":"A server error field_exception occured. Check summary for details.",` +
		`"severity":"CRITICAL","code":1675002,"api_error_code":100,"summary":"Incorrect Query","description":"Invalid value","is_silent":false,` +
		`"is_transient":false,"requires_reauth":false,"allow_user_retry":false,"debug_info":null,"query_path":null,"fbtrace_id":"Btest","www_request_id":"Ctest"}]}`
	wwwRejectedReply = `for (;;);{"__ar":1,"error":1357054,"errorSummary":"Sorry, something went wrong","errorDescription":"Please try closing and re-opening your browser window.","isNotCritical":1,"payload":null}`
)

func TestJudgeRealReactionReplies(t *testing.T) {
	if got := Judge(graphGoneReply, LoginToken); got != TargetGone {
		t.Fatalf("graph 100/33: %v", got)
	}
	if got := Judge(graphQLIncorrectQuery, LoginToken); got != Failed || judged(graphQLIncorrectQuery, LoginToken) {
		t.Fatalf("graphql 1675002: %v judged=%v", got, judged(graphQLIncorrectQuery, LoginToken))
	}
	if !judged(graphGoneReply, LoginToken) {
		t.Fatal("graph 100/33 must match a rule")
	}
}

// bareReactFake serves the token reaction flow for barePost. composite is
// the reply of the reaction on the resolved "owner_post" id; owner is the
// from.id Graph gives for the bare id ("" = none).
func bareReactFake(t *testing.T, owner, composite, graphQL string) (*fakeFB, *[]string) {
	var steps []string
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case isGraphQL(r):
			in := graphQLVars(t, r)["input"].(map[string]any)
			steps = append(steps, "graphql "+fmt.Sprint(in["feedback_id"]))
			io.WriteString(w, graphQL)
		case r.Method == http.MethodPost && r.URL.Path == "/"+barePost+"/reactions":
			steps = append(steps, "react bare")
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, graphGoneReply)
		case r.Method == http.MethodPost && r.URL.Path == "/"+postOwner+"_"+barePost+"/reactions":
			steps = append(steps, "react composite")
			if composite == "" {
				io.WriteString(w, `{"success":true}`)
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, composite)
		case r.URL.Path == "/"+barePost && r.URL.Query().Get("fields") == "id,from{id}":
			steps = append(steps, "lookup owner")
			if owner == "" {
				io.WriteString(w, `{"id":"`+barePost+`"}`)
				return
			}
			io.WriteString(w, `{"id":"`+barePost+`","from":{"id":"`+owner+`"}}`)
		case r.URL.Path == "/"+barePost:
			steps = append(steps, "open post")
			io.WriteString(w, "<html>post</html>")
		default:
			http.Error(w, "unexpected", http.StatusTeapot)
		}
	})
	return f, &steps
}

func TestReactBareIDResolvesBeforeGraphQL(t *testing.T) {
	for _, tok := range []string{otherTestToken, trustedTestToken} {
		f, steps := bareReactFake(t, postOwner, "", graphQLIncorrectQuery)
		s := actionSession(LoginToken, tok, f.hosts())
		if got := s.Perform(context.Background(), "wow", barePost, ""); got.Outcome != Done {
			t.Fatalf("%s: %+v", tok, got)
		}
		want := []string{"react bare", "open post", "lookup owner", "react composite"}
		if !reflect.DeepEqual(*steps, want) {
			t.Fatalf("%s: steps %v want %v", tok, *steps, want)
		}
		for _, r := range f.requests() {
			if strings.HasSuffix(r.URL.Path, "/reactions") && r.URL.Query().Get("type") != "WOW" {
				t.Fatalf("type %q", r.URL.Query().Get("type"))
			}
		}
	}
}

func TestReactBareIDCompositeFallsBackToGraphQL(t *testing.T) {
	ok := `{"data":{"feedback_react":{"feedback":{"can_viewer_react":true}}}}`
	gone := strings.ReplaceAll(graphGoneReply, barePost, postOwner+"_"+barePost)
	f, steps := bareReactFake(t, postOwner, gone, ok)
	s := actionSession(LoginToken, otherTestToken, f.hosts())
	if got := s.Perform(context.Background(), "wow", barePost, ""); got.Outcome != Done {
		t.Fatalf("%+v", got)
	}
	feedback := base64.StdEncoding.EncodeToString([]byte("feedback:" + barePost))
	want := []string{"react bare", "open post", "lookup owner", "react composite", "graphql " + feedback}
	if !reflect.DeepEqual(*steps, want) {
		t.Fatalf("steps %v want %v", *steps, want)
	}
}

func TestReactBareIDUnresolved(t *testing.T) {
	feedback := base64.StdEncoding.EncodeToString([]byte("feedback:" + barePost))
	t.Run("session token tries GraphQL last", func(t *testing.T) {
		f, steps := bareReactFake(t, "", "", graphQLIncorrectQuery)
		s := actionSession(LoginToken, otherTestToken, f.hosts())
		got := s.Perform(context.Background(), "wow", barePost, "")
		if got.Outcome != Failed {
			t.Fatalf("%+v", got)
		}
		want := []string{"react bare", "open post", "lookup owner", "graphql " + feedback}
		if !reflect.DeepEqual(*steps, want) {
			t.Fatalf("steps %v want %v", *steps, want)
		}
	})
	t.Run("app token keeps the Graph verdict", func(t *testing.T) {
		f, steps := bareReactFake(t, "", "", graphQLIncorrectQuery)
		s := actionSession(LoginToken, trustedTestToken, f.hosts())
		if got := s.Perform(context.Background(), "wow", barePost, ""); got.Outcome != TargetGone {
			t.Fatalf("%+v", got)
		}
		want := []string{"react bare", "open post", "lookup owner"}
		if !reflect.DeepEqual(*steps, want) {
			t.Fatalf("steps %v want %v", *steps, want)
		}
	})
}

func TestReactBareIDResolveNetworkFailure(t *testing.T) {
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/reactions") {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, graphGoneReply)
			return
		}
		// Drop the connection on the lookup.
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("no hijacker")
			return
		}
		c, _, _ := hj.Hijack()
		c.Close()
	})
	s := actionSession(LoginToken, otherTestToken, f.hosts())
	if got := s.Perform(context.Background(), "wow", barePost, ""); got.Outcome != NetFail {
		t.Fatalf("%+v", got)
	}
}

func TestCookieRejectedRequestIsFailed(t *testing.T) {
	for _, kind := range []string{"wow", "follow"} {
		helps := 0
		f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/help/":
				helps++
				io.WriteString(w, `<input name="fb_dtsg" value="DTSG1" />`)
			case isGraphQL(r):
				io.WriteString(w, wwwRejectedReply)
			default:
				http.Error(w, "unexpected", http.StatusTeapot)
			}
		})
		s := actionSession(LoginCookie, "c_user=100088888; xs=1", f.hosts())
		got := s.Perform(context.Background(), kind, barePost, "")
		if got.Outcome != Failed || !strings.Contains(got.Note, "1357054") {
			t.Fatalf("%s: %+v", kind, got)
		}
		// The rejected form values are not reused: the next action reloads them.
		s.Perform(context.Background(), kind, barePost, "")
		if helps != 2 {
			t.Fatalf("%s: form page loaded %d times, want 2", kind, helps)
		}
	}
}

func TestCookieGraphQLFormFields(t *testing.T) {
	const (
		dtsg = "NAcTestDtsg:1"
		lsd  = "TestLsdValue"
	)
	sum := 0
	for _, r := range dtsg {
		sum += int(r)
	}
	jazoest := "2" + strconv.Itoa(sum)
	required := []string{
		"av", "__user", "__a", "__req", "__hs", "dpr", "__ccg", "__rev", "__s", "__hsi", "__dyn", "__csr",
		"__comet_req", "fb_dtsg", "jazoest", "lsd", "__spin_r", "__spin_b", "__spin_t",
		"fb_api_caller_class", "fb_api_req_friendly_name", "variables", "server_timestamps", "doc_id",
	}
	var forms []url.Values
	var heads []http.Header
	f := newFakeFB(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/help/":
			// Mobile page: hidden inputs, no jazoest (computed instead).
			io.WriteString(w, `<input type="hidden" name="fb_dtsg" value="`+dtsg+`" /><input type="hidden" name="lsd" value="`+lsd+`" />`)
		case r.URL.Path == "/groups/555/about":
			io.WriteString(w, `<html>group</html>`)
		case isGraphQL(r):
			r.ParseForm()
			forms = append(forms, r.PostForm)
			heads = append(heads, r.Header)
			io.WriteString(w, `{"data":{}}`)
		default:
			http.Error(w, "unexpected", http.StatusTeapot)
		}
	})
	s := actionSession(LoginCookie, "c_user=100088888; xs=1", f.hosts())
	ctx := context.Background()
	s.Perform(ctx, "wow", barePost, "")
	s.Perform(ctx, "follow", "100012345", "")
	s.Perform(ctx, "like_page", "100012346", "")
	s.Perform(ctx, "join_group", "555", "")
	if len(forms) != 4 {
		t.Fatalf("%d GraphQL requests", len(forms))
	}
	friendly := []string{"CometUFIFeedbackReactMutation", "CometUserFollowMutation", "CometUserFollowMutation", "GroupCometJoinForumMutation"}
	for i, form := range forms {
		for _, k := range required {
			if _, ok := form[k]; !ok {
				t.Fatalf("request %d lacks %s: %v", i, k, form)
			}
		}
		if form.Get("fb_dtsg") != dtsg || form.Get("lsd") != lsd || form.Get("jazoest") != jazoest {
			t.Fatalf("request %d form keys %q %q %q", i, form.Get("fb_dtsg"), form.Get("lsd"), form.Get("jazoest"))
		}
		if form.Get("__req") != strconv.FormatInt(int64(i+1), 36) || form.Get("__a") != "1" || form.Get("__comet_req") != "15" {
			t.Fatalf("request %d counters %v", i, form)
		}
		if form.Get("av") != "100088888" || form.Get("__user") != "100088888" || form.Get("fb_api_caller_class") != "RelayModern" ||
			form.Get("server_timestamps") != "true" || form.Get("fb_api_req_friendly_name") != friendly[i] {
			t.Fatalf("request %d form %v", i, form)
		}
		h := heads[i]
		if h.Get("X-Fb-Friendly-Name") != friendly[i] || h.Get("Sec-Fetch-Site") != "same-origin" || h.Get("Cache-Control") != "no-cache" ||
			h.Get("Content-Type") != "application/x-www-form-urlencoded" {
			t.Fatalf("request %d headers %v", i, h)
		}
	}
	if forms[3].Get("fb_api_analytics_tags") == "" {
		t.Fatal("join form lacks fb_api_analytics_tags")
	}
}

func TestFormKeysFromWWWPage(t *testing.T) {
	page := `["DTSGInitialData",[],{"token":"NAcW"}],["LSD",[],{"token":"LsdW"}]<input name="jazoest" value="25123" />`
	k := formKeysFrom("NAcW", page)
	if k != (formKeys{dtsg: "NAcW", lsd: "LsdW", jazoest: "25123"}) {
		t.Fatalf("%+v", k)
	}
	if got := jazoestFor("ab"); got != "2195" {
		t.Fatalf("jazoest %q", got)
	}
	// A page that embeds the token is used with its own lsd.
	s := actionSession(LoginCookie, "c_user=100088888", Hosts{})
	got, err := s.formTokenFor(context.Background(), page)
	if err != nil || got.lsd != "LsdW" || got.dtsg != "NAcW" {
		t.Fatalf("%+v %v", got, err)
	}
}
