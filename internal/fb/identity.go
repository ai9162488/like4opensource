package fb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"like4likes-tool/internal/netx"
)

// Identity is who a session is logged in as.
type Identity struct {
	UID    string
	Name   string
	IsPage bool
}

// WhoAmI checks the login and returns the account identity. On success the
// session UID is updated. Dead logins return an error wrapping ErrLoginDead;
// transport failures are returned unchanged (see netx.IsNetFailure).
func (s *Session) WhoAmI(ctx context.Context) (Identity, error) {
	if s.Kind == LoginCookie {
		return s.whoAmICookie(ctx)
	}
	return s.whoAmIToken(ctx)
}

// graphMe is the subset of a Graph /me reply we read.
type graphMe struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Category string `json:"category"`
	Metadata struct {
		Type string `json:"type"`
	} `json:"metadata"`
}

// graphGet fetches a Graph URL and decodes it into v. Error bodies are run
// through Judge so a dead token surfaces as ErrLoginDead.
func (s *Session) graphGet(ctx context.Context, rawURL string, v any) error {
	return s.graphGetOnce(ctx, rawURL, v, true)
}

func (s *Session) graphGetOnce(ctx context.Context, rawURL string, v any, mayClear bool) error {
	rep, err := s.get(ctx, rawURL)
	if err != nil {
		return err
	}
	switch Judge(rep.Body, s.Kind) {
	case LoginDead:
		return fmt.Errorf("%w (%s)", ErrLoginDead, graphErrorCode(rep.Body))
	case Retry:
		// Automation notice (190/459): dismiss it once, as actions do; if it
		// stays, the account must pass the checkpoint in a browser.
		if mayClear {
			ok, cerr := s.clearAutomationNotice(ctx)
			switch {
			case ok:
				return s.graphGetOnce(ctx, rawURL, v, false)
			case cerr != nil && !errors.Is(cerr, ErrLoginDead):
				return cerr
			}
		}
		return fmt.Errorf("%w (%s, automation checkpoint)", ErrLoginDead, graphErrorCode(rep.Body))
	}
	if rep.Status != 200 {
		return fmt.Errorf("fb: graph status %d (%s)", rep.Status, graphErrorCode(rep.Body))
	}
	if err := json.Unmarshal([]byte(rep.Body), v); err != nil {
		return errors.New("fb: unexpected graph reply")
	}
	return nil
}

// isHardFailure reports errors that must stop identity probing: a dead
// login, a cancelled context or a transport failure.
func isHardFailure(err error) bool {
	return errors.Is(err, ErrLoginDead) || errors.Is(err, context.Canceled) || netx.IsNetFailure(err)
}

// whoAmIToken reads id + name + user/page from the token. metadata{type} is
// the fast path. Newer Graph versions drop metadata (or reject the field),
// so then id+name are read on their own and a separate "category" probe
// decides: only pages have that field, and a User node rejects it, so any
// soft failure or empty category means "user".
func (s *Session) whoAmIToken(ctx context.Context) (Identity, error) {
	var me graphMe
	q := url.Values{"metadata": {"1"}, "fields": {"id,name,metadata{type}"}}
	err := s.graphGet(ctx, s.Hosts.Graph+"/me?"+q.Encode(), &me)
	if err != nil && isHardFailure(err) {
		return Identity{}, err
	}
	kind := ""
	if err == nil {
		kind = me.Metadata.Type
	} else {
		me = graphMe{}
		q := url.Values{"fields": {"id,name"}}
		if err := s.graphGet(ctx, s.Hosts.Graph+"/me?"+q.Encode(), &me); err != nil {
			return Identity{}, err
		}
	}
	if me.Name == "" || me.ID == "" {
		return Identity{}, errors.New("fb: token reply has no id/name")
	}
	if kind == "" {
		var cat graphMe
		q := url.Values{"fields": {"category"}}
		err := s.graphGet(ctx, s.Hosts.Graph+"/me?"+q.Encode(), &cat)
		if err != nil && isHardFailure(err) {
			return Identity{}, err
		}
		kind = "user"
		if err == nil && cat.Category != "" {
			kind = "page"
		}
	}
	s.UID = me.ID
	return Identity{UID: me.ID, Name: me.Name, IsPage: kind == "page"}, nil
}

var reTitle = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

// whoAmICookie proves the cookie is logged in by loading the form token,
// then reads the display name from the profile page title. A missing name
// is not an error: the form token already proved the login.
func (s *Session) whoAmICookie(ctx context.Context) (Identity, error) {
	if s.UID == "" {
		return Identity{}, fmt.Errorf("%w: cookie has no c_user", ErrLoginDead)
	}
	if _, err := s.loadFormToken(ctx); err != nil {
		return Identity{}, err
	}
	rep, err := s.get(ctx, s.Hosts.WWW+"/profile.php?id="+url.QueryEscape(s.UID))
	if err != nil {
		return Identity{}, err
	}
	if landedOnLogin(rep) {
		s.dropFormToken()
		return Identity{}, fmt.Errorf("%w: redirected to %s", ErrLoginDead, rep.URL.Path)
	}
	return Identity{UID: s.UID, Name: pageTitleName(rep.Body)}, nil
}

// landedOnLogin reports whether a www request ended on the login or
// checkpoint page instead of the requested one.
func landedOnLogin(rep reply) bool {
	if rep.URL == nil {
		return false
	}
	p := strings.ToLower(rep.URL.Path)
	return strings.HasPrefix(p, "/login") || strings.HasPrefix(p, "/checkpoint")
}

// pageTitleName extracts "Name" from "<title>Name | Facebook</title>".
func pageTitleName(body string) string {
	m := reTitle.FindStringSubmatch(body)
	if m == nil {
		return ""
	}
	name := strings.TrimSpace(html.UnescapeString(m[1]))
	if i := strings.LastIndex(name, " | "); i >= 0 {
		name = strings.TrimSpace(name[:i])
	}
	if name == "Facebook" {
		return ""
	}
	return name
}

// Form token (fb_dtsg) patterns: the hidden input on mobile pages and the
// DTSGInitialData config on www pages.
var (
	reFormInput = regexp.MustCompile(`fb_dtsg" value="([^"]+)"`)
	reFormInit  = regexp.MustCompile(`DTSGInitialData",\[\],\{"token":"([^"]+)"`)
)

// Companion form values read from the page that carried fb_dtsg: lsd (the
// LSD config on www pages, the hidden input on mobile pages) and jazoest
// (hidden input; computed from fb_dtsg when the page has none).
var (
	reLSDInit      = regexp.MustCompile(`"LSD",\[\],\{"token":"([^"]+)"`)
	reLSDInput     = regexp.MustCompile(`name="lsd" value="([^"]+)"`)
	reJazoestInput = regexp.MustCompile(`name="jazoest" value="(\d+)"`)
)

// formKeys are the hidden values every www GraphQL form carries.
type formKeys struct {
	dtsg, lsd, jazoest string
}

// formKeysFrom pairs a form token with the lsd and jazoest of the page it
// came from. A page without jazoest gets the browser's own checksum.
func formKeysFrom(dtsg, page string) formKeys {
	k := formKeys{dtsg: dtsg}
	for _, re := range []*regexp.Regexp{reLSDInit, reLSDInput} {
		if m := re.FindStringSubmatch(page); m != nil {
			k.lsd = m[1]
			break
		}
	}
	if m := reJazoestInput.FindStringSubmatch(page); m != nil {
		k.jazoest = m[1]
	} else {
		k.jazoest = jazoestFor(dtsg)
	}
	return k
}

// jazoestFor is the checksum a browser sends next to fb_dtsg: "2" followed
// by the sum of the token's character codes.
func jazoestFor(dtsg string) string {
	sum := 0
	for _, r := range dtsg {
		sum += int(r)
	}
	return "2" + strconv.Itoa(sum)
}

// dropFormToken forgets the cached form values (the cookie was logged out).
func (s *Session) dropFormToken() {
	s.formToken = ""
	s.form = formKeys{}
}

// loadFormKeys returns the cached form values, loading them when needed.
func (s *Session) loadFormKeys(ctx context.Context) (formKeys, error) {
	if _, err := s.loadFormToken(ctx); err != nil {
		return formKeys{}, err
	}
	return s.form, nil
}

// formTokenDialogQuery is the OAuth dialog used as the last place to find a
// form token. client_id is Facebook's public app id for this dialog, not a
// secret.
const formTokenDialogQuery = "redirect_uri=fbconnect%3A%2F%2Fsuccess&response_type=token%2Ccode&client_id=356275264482347"

// errNoFormToken means none of the pages carried a form token.
var errNoFormToken = errors.New("fb: no form token found")

// loadFormToken returns the cookie login's fb_dtsg form token, trying the
// mobile help page, then the www home page, then the OAuth dialog. The token
// is cached together with the lsd and jazoest of the same page (s.form). Three consecutive calls that find no token mean the cookie is
// logged out (ErrLoginDead); transport failures are returned unchanged and
// do not count toward that streak.
func (s *Session) loadFormToken(ctx context.Context) (string, error) {
	if s.formToken != "" {
		return s.formToken, nil
	}
	steps := []struct {
		url string
		res []*regexp.Regexp
	}{
		{s.Hosts.Mobile + "/help/", []*regexp.Regexp{reFormInput, reFormInit}},
		{s.Hosts.WWW + "/", []*regexp.Regexp{reFormInit}},
		{s.Hosts.WWW + "/v2.3/dialog/oauth?" + formTokenDialogQuery, []*regexp.Regexp{reFormInit}},
	}
	for _, st := range steps {
		rep, err := s.get(ctx, st.url)
		if err != nil {
			return "", err
		}
		for _, re := range st.res {
			if m := re.FindStringSubmatch(rep.Body); m != nil {
				s.formToken = m[1]
				s.form = formKeysFrom(m[1], rep.Body)
				s.formFails = 0
				return s.formToken, nil
			}
		}
	}
	s.formFails++
	if s.formFails >= 3 {
		return "", fmt.Errorf("%w: no form token %d times in a row", ErrLoginDead, s.formFails)
	}
	return "", errNoFormToken
}

// graphErrorCode summarises a Graph error body as "code C/S" for error
// messages. Bodies are never copied verbatim: some echo the access token.
func graphErrorCode(body string) string {
	var e struct {
		Error struct {
			Code    int   `json:"code"`
			Subcode int64 `json:"error_subcode"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(body), &e) != nil || e.Error.Code == 0 {
		return "no error code"
	}
	code := fmt.Sprintf("code %d/%d", e.Error.Code, e.Error.Subcode)
	// 190 with subcode 490 / 459: the account is held at a checkpoint.
	if e.Error.Code == 190 && (e.Error.Subcode == 490 || e.Error.Subcode == 459) {
		code += " checkpoint"
	}
	return code
}
