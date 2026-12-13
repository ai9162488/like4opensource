// Package fb talks to Facebook on behalf of one account, logged in either by
// an access token (Graph API) or by a browser cookie (www / GraphQL).
package fb

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"like4likes-tool/internal/netx"
)

// LoginKind says how an account is logged in.
type LoginKind string

const (
	LoginToken  LoginKind = "token"
	LoginCookie LoginKind = "cookie"
)

// ErrLoginDead means Facebook no longer accepts the account's token/cookie
// (expired, checkpoint, logged out). The account must be updated by the user.
var ErrLoginDead = errors.New("fb: login is no longer valid")

// maxBody caps how much of a response is read; www pages are large but the
// parts we need sit well within this.
const maxBody = 4 << 20

// defaultTimeout is used when NewSession gets no client.
const defaultTimeout = 30 * time.Second

// Session is one logged-in Facebook account.
//
// A Session is owned by a single worker goroutine and is not safe for
// concurrent use (formToken / form / formFails / reqSeq are unguarded on
// purpose).
type Session struct {
	Kind      LoginKind
	Token     string
	Cookie    string
	UID       string
	UserAgent string
	HTTP      *http.Client
	Hosts     Hosts

	// formToken is the cached fb_dtsg form token (cookie logins).
	formToken string
	// form holds formToken with the lsd and jazoest of the page it came from.
	form formKeys
	// reqSeq numbers www GraphQL requests (the "__req" form value).
	reqSeq int
	// formFails counts consecutive loadFormToken calls that found no token.
	formFails int
	// pause waits between action retries; nil means a real, cancellable
	// sleep. Tests replace it so retry loops run instantly.
	pause func(ctx context.Context, d time.Duration) error
}

// NewSession builds a session. secret is the access token (LoginToken) or the
// cookie string (LoginCookie); for cookies the UID is read from c_user.
// A nil hc gets a direct client with a 30 s timeout.
func NewSession(kind LoginKind, secret, ua string, hc *http.Client) *Session {
	if hc == nil {
		hc = netx.NewClient(netx.ProxySpec{}, defaultTimeout)
	}
	s := &Session{Kind: kind, UserAgent: ua, HTTP: hc, Hosts: DefaultHosts}
	secret = strings.TrimSpace(secret)
	if kind == LoginCookie {
		s.Cookie = secret
		s.UID = cookieUID(secret)
	} else {
		s.Token = secret
	}
	return s
}

// WithCookie attaches the browser cookie a token was taken from (token
// logins only; a cookie login already holds its cookie). Session-bound
// tokens are refused by Graph without it. It returns s.
func (s *Session) WithCookie(cookie string) *Session {
	if s.Kind == LoginToken {
		s.Cookie = strings.TrimSpace(cookie)
	}
	return s
}

// CookieUID returns the numeric c_user value of a cookie string, or "".
func CookieUID(cookie string) string { return cookieUID(cookie) }

var reDigitsOnly = regexp.MustCompile(`^\d+$`)

// cookieUID returns the numeric c_user value of a cookie string, or "".
// Surrounding quotes and percent-encoding around the value are tolerated.
func cookieUID(cookie string) string {
	for _, part := range strings.Split(cookie, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && strings.TrimSpace(k) == "c_user" {
			v = strings.Trim(strings.TrimSpace(v), `"'`)
			if u, err := url.QueryUnescape(v); err == nil {
				v = strings.Trim(strings.TrimSpace(u), `"'`)
			}
			if reDigitsOnly.MatchString(v) {
				return v
			}
			return ""
		}
	}
	return ""
}

// reply is a raw Facebook response. Body is read whatever the status code,
// because Graph errors come back as 4xx with a JSON body.
type reply struct {
	Status int
	Body   string
	URL    *url.URL // final URL after redirects
}

// send performs one request with the session's identity attached:
// User-Agent always, "Authorization: OAuth <token>" for token logins (keeps
// the token out of URLs and logs), Cookie for cookie logins and for token
// logins that carry their session cookie (see WithCookie). A non-nil form
// is sent url-encoded. Transport errors are returned unchanged so
// netx.IsNetFailure can classify them.
func (s *Session) send(ctx context.Context, method, rawURL string, form url.Values, extra http.Header) (reply, error) {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return reply{}, err
	}
	for k, vs := range extra {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if s.UserAgent != "" {
		req.Header.Set("User-Agent", s.UserAgent)
	}
	switch s.Kind {
	case LoginToken:
		if s.Token != "" {
			req.Header.Set("Authorization", "OAuth "+s.Token)
		}
		// Session-bound tokens (EAAG/EAAB from a browser session) are refused
		// without the cookie they came from; send it when the account has one.
		if s.Cookie != "" {
			req.Header.Set("Cookie", s.Cookie)
		}
	case LoginCookie:
		if s.Cookie != "" {
			req.Header.Set("Cookie", s.Cookie)
		}
	}
	resp, err := s.HTTP.Do(req)
	if err != nil {
		return reply{}, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return reply{}, err
	}
	return reply{Status: resp.StatusCode, Body: string(b), URL: resp.Request.URL}, nil
}

// get is send with GET and no form.
func (s *Session) get(ctx context.Context, rawURL string) (reply, error) {
	return s.send(ctx, http.MethodGet, rawURL, nil, nil)
}
