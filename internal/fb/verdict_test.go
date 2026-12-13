package fb

import (
	"os"
	"path/filepath"
	"testing"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestJudge(t *testing.T) {
	cases := []struct {
		file string
		kind LoginKind
		want Outcome
	}{
		{"gone_object.json", LoginToken, TargetGone},
		{"gone_1446034.json", LoginCookie, TargetGone},
		{"blocked_title.json", LoginToken, Blocked},
		{"blocked_abusive.json", LoginToken, Blocked},
		{"blocked_368.json", LoginToken, Blocked},
		{"blocked_368.json", LoginCookie, Blocked},
		{"dead_expired.json", LoginToken, LoginDead},
		{"dead_checkpoint.json", LoginToken, LoginDead},
		{"dead_malformed.json", LoginToken, LoginDead},
		{"automation.json", LoginToken, Retry},
		{"automation.json", LoginCookie, Retry},
		{"success.json", LoginToken, Failed},
		{"success.json", LoginCookie, Failed},
		{"singular.json", LoginToken, Failed},
	}
	for _, c := range cases {
		if got := Judge(fixture(t, c.file), c.kind); got != c.want {
			t.Errorf("%s (%s): got %v want %v", c.file, c.kind, got, c.want)
		}
	}
}

func TestJudgeInlineRules(t *testing.T) {
	cases := []struct {
		body string
		kind LoginKind
		want Outcome
	}{
		// Order: a body that is both "gone" and "blocked" is gone.
		{`{"error":{"message":"does not exist","code":368,"error_subcode":1390008}}`, LoginToken, TargetGone},
		// Blocked beats the automation notice.
		{`temporarily restricted 601051028565049`, LoginToken, Blocked},
		// Automation notice beats token death.
		{`601051028565049 Malformed access token`, LoginToken, Retry},
		{`{"code": 368, "error_subcode": 1390008}`, LoginToken, Blocked},
		{`{"code":368}`, LoginToken, Failed},
		{`1390008`, LoginToken, Failed},
		{`We limit how often you can post`, LoginCookie, Blocked},
		{`fb_blocked`, LoginToken, Blocked},
		{`not fb_blocked`, LoginToken, Failed},
		{`{"code":1357006,"x":1}`, LoginToken, TargetGone},
		{`{"code":1357006}`, LoginToken, Failed},
		{`Error finding the requested comment`, LoginToken, TargetGone},
		{`nonexisting field (abc)`, LoginToken, TargetGone},
		{`Cannot access object_id 123`, LoginToken, TargetGone},
		{`The url you supplied is invalid`, LoginToken, TargetGone},
		{`User cannot subscribe to this profile`, LoginToken, TargetGone},
		{`Service temporarily unavailable`, LoginToken, TargetGone},
		{`The session has been invalidated because the user changed their password`, LoginToken, LoginDead},
		{`Sessions for the user are not allowed because the user is not a confirmed user`, LoginToken, LoginDead},
		{`Error loading application`, LoginToken, LoginDead},
		{`This Page access token belongs to a Page that is not accessible`, LoginToken, LoginDead},
		{`Invalid OAuth access token - Cannot parse access token`, LoginToken, LoginDead},
		// Token-death strings are only meaningful for token logins.
		{`Malformed access token`, LoginCookie, Failed},
		// Cookie sentinels are whole-body matches and cookie-only.
		{`acc_noveri`, LoginCookie, LoginDead},
		{`cookie_not_login`, LoginCookie, LoginDead},
		{`cookie_not_login`, LoginToken, Failed},
		{`x acc_noveri`, LoginCookie, Failed},
		{``, LoginToken, Failed},
	}
	for _, c := range cases {
		if got := Judge(c.body, c.kind); got != c.want {
			t.Errorf("%q (%s): got %v want %v", c.body, c.kind, got, c.want)
		}
	}
}

func TestOutcomeZeroIsNotDone(t *testing.T) {
	var o Outcome
	if o == Done {
		t.Fatal("zero Outcome must not mean Done")
	}
	if Done.String() != "done" || LoginDead.String() != "login_dead" {
		t.Fatalf("names: %s %s", Done, LoginDead)
	}
}
