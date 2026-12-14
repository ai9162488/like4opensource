// Package intake turns pasted or imported account text into structured lines
// for the "Add accounts" preview. It never decodes or alters a secret.
package intake

import (
	"fmt"
	"net"
	"regexp"
	"strings"

	"like4likes-tool/internal/fb"
	"like4likes-tool/internal/netx"
)

// Format names a column layout. Explicit formats split on '|' or tab only,
// because cookies contain ';' and ' '.
type Format string

const (
	FormatAuto        Format = "auto"
	FormatTokenProxy  Format = "token|proxy"
	FormatCookieProxy Format = "cookie|proxy"
	FormatShop        Format = "uid|password|2fa|cookie|token|proxy"
	FormatEmail       Format = "email|password|cookie|proxy"
	FormatCustom      Format = "custom"
)

// Line is one parsed input line. Err is plain English meant for end users.
type Line struct {
	No     int // 1-based line number in the pasted text (blank lines count)
	Raw    string
	Login  fb.LoginKind
	Secret string // the token, or the cookie when there is no token
	Cookie string // the cookie when the line has one (kept even next to a token)
	Proxy  string // canonical netx.ProxySpec string; empty = direct
	// UIDHint is the account id found in c_user or a digit field (a leading
	// field in auto mode, the uid column in explicit formats).
	UIDHint string
	// UIDSure is true only when UIDHint comes from the cookie's c_user. A
	// digit field is only a guess: callers must confirm it with a login
	// check before trusting it.
	UIDSure bool
	Err     string
}

var (
	tokenRe   = regexp.MustCompile(`EAA[A-Za-z0-9]{20,}`)
	uidRe     = regexp.MustCompile(`^\d{5,20}$`)
	cookieRe  = regexp.MustCompile(`(?i)^\s*cookie\s*:\s*`)
	hardSplit = regexp.MustCompile(`[|\t]`)
	softSplit = regexp.MustCompile(`[|\t,;\s]+`)
	// A run of key=value pairs joined by "; " / ";" / spaces.
	pairRun = regexp.MustCompile(`[A-Za-z0-9_.\-]+=[^;\s|,"]*(?:(?:;[ ]*|[ ]+)[A-Za-z0-9_.\-]+=[^;\s|,"]*)*`)
)

// customRoles are the column names a custom order may use. password, 2fa and
// email name columns the tool reads past like skip: they are never stored or
// logged, the names only tell the user which column is which.
var customRoles = map[string]bool{
	"token": true, "cookie": true, "proxy": true, "uid": true,
	"password": true, "2fa": true, "email": true, "skip": true,
}

// MaxCustomColumns is the most columns a custom order may name (the UI's
// column picker stops at the same number). Cells past the last named column
// are ignored.
const MaxCustomColumns = 12

// Parse splits text into lines and parses each one. custom lists column roles
// (token cookie proxy uid password 2fa email skip) and is used only with
// FormatCustom.
func Parse(text string, f Format, custom []string) []Line {
	var out []Line
	seenUID := map[string]int{}
	seenSecret := map[string]int{}
	for i, raw := range strings.Split(text, "\n") {
		s := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		l := parseLine(s, f, custom)
		l.No, l.Raw = i+1, s
		if l.Err == "" {
			// Only an id read from c_user can make two lines the same
			// account; a guessed digit field never drops a line.
			if n, ok := seenUID[l.UIDHint]; ok && l.UIDSure {
				l.Err = fmt.Sprintf("Duplicate of line %d", n)
			} else if n, ok := seenSecret[l.Secret]; ok {
				l.Err = fmt.Sprintf("Duplicate of line %d", n)
			} else {
				if l.UIDSure {
					seenUID[l.UIDHint] = l.No
				}
				seenSecret[l.Secret] = l.No
			}
		}
		out = append(out, l)
	}
	return out
}

type fields struct{ token, cookie, proxy, uid string }

func parseLine(s string, f Format, custom []string) Line {
	s = stripWrap(s)
	switch f {
	case FormatTokenProxy:
		return explicit(s, []string{"token", "proxy"})
	case FormatCookieProxy:
		return explicit(s, []string{"cookie", "proxy"})
	case FormatShop:
		return explicit(s, []string{"uid", "skip", "skip", "cookie", "token", "proxy"})
	case FormatEmail:
		return explicit(s, []string{"skip", "skip", "cookie", "proxy"})
	case FormatCustom:
		if len(custom) > MaxCustomColumns {
			return Line{Err: fmt.Sprintf("Too many columns. Use at most %d.", MaxCustomColumns)}
		}
		for _, r := range custom {
			if !customRoles[r] {
				return Line{Err: fmt.Sprintf("Unknown column %q. Use token, cookie, proxy, uid, password, 2fa, email or skip.", r)}
			}
		}
		hasSecret := false
		for _, r := range custom {
			hasSecret = hasSecret || r == "token" || r == "cookie"
		}
		if !hasSecret {
			return Line{Err: "Choose which column holds the token or cookie."}
		}
		return explicit(s, custom)
	}
	return auto(s)
}

// stripWrap removes quotes that wrap the whole line, only when the same quote
// does not appear anywhere else (so CSV-style "a","b" is left for per-field trimming).
func stripWrap(s string) string {
	for {
		s = strings.TrimSpace(s)
		if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] && !strings.ContainsRune(s[1:len(s)-1], rune(s[0])) {
			s = s[1 : len(s)-1]
			continue
		}
		return s
	}
}

// trimQuotes trims quote characters and spaces from both ends of one field.
func trimQuotes(s string) string { return strings.Trim(s, "\"' \t") }

func cleanCookie(c string) string {
	c = strings.TrimSpace(cookieRe.ReplaceAllString(trimQuotes(c), ""))
	return strings.Trim(c, "; \t\"'")
}

// auto finds the cookie run first, then splits what remains on any separator.
func auto(s string) Line {
	s = cookieRe.ReplaceAllString(s, "")
	var fl fields
	rest := s
	for _, loc := range pairRun.FindAllStringIndex(s, -1) {
		run := cleanCookie(s[loc[0]:loc[1]])
		if hasKey(run, "c_user") || hasKey(run, "xs") {
			fl.cookie = run
			rest = s[:loc[0]] + "|" + s[loc[1]:]
			break
		}
	}
	parts := softSplit.Split(rest, -1)
	for i, p := range parts {
		p = trimQuotes(p)
		parts[i] = p
		if fl.token == "" {
			fl.token = tokenRe.FindString(p)
		}
	}
	if len(parts) > 0 && uidRe.MatchString(parts[0]) {
		fl.uid = parts[0]
	}
	for _, p := range parts {
		if p == "" || tokenRe.MatchString(p) || uidRe.MatchString(p) {
			continue
		}
		if spec, ok, err := autoProxy(p); err != nil {
			return Line{Err: errProxy}
		} else if ok {
			fl.proxy = spec
			break
		}
	}
	return build(fl)
}

// errProxy never echoes the field: it may hold a password.
const errProxy = "The proxy is not valid. Use host:port, host:port:user:pass or http://host:port."

// hostNameRe is a DNS host name with at least one dot and a letter TLD.
var hostNameRe = regexp.MustCompile(`^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}$`)

// autoProxy decides whether a free-form field is a proxy. Without a scheme an
// IP address (IPv4 or bracketed IPv6) or localhost qualifies in every form; a
// host name only in the four-part host:port:user:pass form (no "@"), so
// passwords such as "my.pass:1234" or "abc@host.com:99" are never misread.
// Other host-name forms need an http:// or socks5:// prefix.
func autoProxy(p string) (string, bool, error) {
	scheme := strings.Contains(p, "://")
	if !scheme && !strings.Contains(p, ":") {
		return "", false, nil
	}
	spec, err := netx.ParseProxy(p)
	if err != nil {
		if scheme {
			return "", false, err
		}
		return "", false, nil
	}
	if !scheme && spec.Host != "localhost" && net.ParseIP(spec.Host) == nil && !hostNameProxy(p, spec) {
		return "", false, nil
	}
	return spec.String(), true, nil
}

// hostNameProxy reports whether a scheme-less field is host:port:user:pass
// with a host name (spec is the field already parsed).
func hostNameProxy(p string, spec netx.ProxySpec) bool {
	return strings.Count(p, ":") == 3 && !strings.ContainsAny(p, "@[]") &&
		hostNameRe.MatchString(spec.Host) && spec.User != "" && spec.Pass != ""
}

func explicit(s string, roles []string) Line {
	cells := hardSplit.Split(s, -1)
	var fl fields
	for i, c := range cells {
		if i >= len(roles) {
			break
		}
		c = trimQuotes(c)
		if c == "" {
			continue
		}
		switch roles[i] {
		case "token":
			t := tokenRe.FindString(c)
			if t == "" {
				if strings.Contains(c, "c_user=") || strings.Contains(c, "xs=") {
					return Line{Err: "This column should hold a token, but it holds a cookie. Pick another format."}
				}
				return Line{Err: "No token found. A token starts with EAA."}
			}
			fl.token = t
		case "cookie":
			if tokenRe.MatchString(c) && !strings.Contains(c, "=") {
				return Line{Err: "This column should hold a cookie, but it holds a token. Pick another format."}
			}
			fl.cookie = cleanCookie(c)
		case "proxy":
			spec, err := netx.ParseProxy(c)
			if err != nil {
				return Line{Err: errProxy}
			}
			fl.proxy = spec.String()
		case "uid":
			if uidRe.MatchString(c) {
				fl.uid = c
			}
		default: // password, 2fa, email, skip: read past, never kept
		}
	}
	return build(fl)
}

func hasKey(cookie, key string) bool {
	for _, p := range strings.Split(cookie, ";") {
		if k, _, ok := strings.Cut(strings.TrimSpace(p), "="); ok && k == key {
			return true
		}
	}
	return false
}

// cookieValue returns the raw (never decoded) value of key, or "".
func cookieValue(cookie, key string) string {
	for _, p := range strings.Split(cookie, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
		if ok && k == key {
			return v
		}
	}
	return ""
}

func build(fl fields) Line {
	l := Line{Proxy: fl.proxy, UIDHint: fl.uid}
	cookieOK, cookieErr := "", ""
	if fl.cookie != "" {
		switch {
		case cookieValue(fl.cookie, "c_user") == "":
			cookieErr = "Cookie is missing c_user. Log in again and copy the whole cookie."
		case cookieValue(fl.cookie, "xs") == "":
			cookieErr = "Cookie is missing xs. Log in again and copy the whole cookie."
		default:
			cookieOK = fl.cookie
		}
		if c := cookieValue(fl.cookie, "c_user"); uidRe.MatchString(c) {
			l.UIDHint, l.UIDSure = c, true
		}
	}
	switch {
	case fl.token != "":
		l.Login, l.Secret, l.Cookie = fb.LoginToken, fl.token, cookieOK
	case cookieOK != "":
		l.Login, l.Secret, l.Cookie = fb.LoginCookie, cookieOK, cookieOK
	case cookieErr != "":
		l.Err = cookieErr
	default:
		l.Err = "No token or cookie found."
	}
	return l
}
