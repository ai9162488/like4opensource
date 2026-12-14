package intake

import (
	"strings"
	"testing"

	"like4likes-tool/internal/fb"
)

const (
	tokA = "EAAGabcdefghijklmnopqrstuvwxyz0123456789ABCD"
	tokB = "EAAGzyxwvutsrqponmlkjihgfedcba9876543210ZYXW"
	tokC = "EAABqwertyuiopasdfghjklzxcvbnm1234567890QWER"
	ck4  = "c_user=61553208874419;xs=38%3AkP9fAbCd%3A2%3A1700000000;datr=Zx9y"
	ck2  = "c_user=100072318855102; xs=41%3Av9Kc%3A2; fr=0abc.AWX_1; datr=qq"
)

func TestMockupLines(t *testing.T) {
	text := strings.Join([]string{
		"100089441207733|Pass123|JBSWY3DPEHPK3PXP|c_user=100089441207733; xs=7%3Aabc|" + tokA + "|45.86.201.14:8000:u1:p1",
		ck2 + " socks5://us:pw@9.9.9.9:1080",
		tokB,
		"mail@example.com\tsecret1\t" + ck4,
		"c_user=61550; xs=",
		tokC + ",23.94.55.120:6012",
		"100090015566241|" + tokB + "x",
	}, "\n")
	got := Parse(text, FormatAuto, nil)
	if len(got) != 7 {
		t.Fatalf("lines = %d", len(got))
	}
	l := got[0]
	if l.Err != "" || l.Login != fb.LoginToken || l.Secret != tokA || l.Proxy != "http://u1:p1@45.86.201.14:8000" || l.UIDHint != "100089441207733" || l.Cookie == "" {
		t.Errorf("line1 = %+v", l)
	}
	l = got[1]
	if l.Err != "" || l.Login != fb.LoginCookie || l.Secret != ck2 || l.Proxy != "socks5://us:pw@9.9.9.9:1080" || l.UIDHint != "100072318855102" {
		t.Errorf("line2 = %+v", l)
	}
	l = got[2]
	if l.Err != "" || l.Login != fb.LoginToken || l.Secret != tokB || l.Proxy != "" {
		t.Errorf("line3 = %+v", l)
	}
	l = got[3]
	if l.Err != "" || l.Login != fb.LoginCookie || l.Secret != ck4 || l.UIDHint != "61553208874419" || l.Proxy != "" {
		t.Errorf("line4 = %+v", l)
	}
	l = got[4]
	if !strings.Contains(l.Err, "xs") {
		t.Errorf("line5 = %+v", l)
	}
	l = got[5]
	if l.Err != "" || l.Login != fb.LoginToken || l.Secret != tokC || l.Proxy != "http://23.94.55.120:6012" {
		t.Errorf("line6 = %+v", l)
	}
	l = got[6]
	if l.Err != "" || l.Login != fb.LoginToken || l.UIDHint != "100090015566241" {
		t.Errorf("line7 = %+v", l)
	}
	for i, g := range got {
		if g.No != i+1 {
			t.Errorf("line %d has No %d", i, g.No)
		}
	}
}

func TestMessyInput(t *testing.T) {
	text := "\"" + tokA + "\"  \r\n\r\n# comment\r\nCookie: " + ck2 + "   \r\n'" + tokB + "|1.2.3.4:80'\r\n"
	got := Parse(text, FormatAuto, nil)
	if len(got) != 3 {
		t.Fatalf("lines = %d: %+v", len(got), got)
	}
	if got[0].Secret != tokA || got[0].Err != "" || got[0].No != 1 {
		t.Errorf("quoted token = %+v", got[0])
	}
	if got[1].Secret != ck2 || got[1].Login != fb.LoginCookie || got[1].No != 4 {
		t.Errorf("cookie prefix = %+v", got[1])
	}
	if got[2].Secret != tokB || got[2].Proxy != "http://1.2.3.4:80" {
		t.Errorf("quoted pair = %+v", got[2])
	}
}

func TestCookieValueNeverDecoded(t *testing.T) {
	got := Parse("c_user=100072318855102; xs=41%3Av9Kc", FormatAuto, nil)
	if got[0].Secret != "c_user=100072318855102; xs=41%3Av9Kc" {
		t.Errorf("secret changed: %q", got[0].Secret)
	}
}

func TestNoSecret(t *testing.T) {
	got := Parse("hello world\nc_user=123456; datr=x", FormatAuto, nil)
	if got[0].Err != "No token or cookie found." {
		t.Errorf("err = %q", got[0].Err)
	}
	if !strings.Contains(got[1].Err, "xs") {
		t.Errorf("err = %q", got[1].Err)
	}
	if !strings.Contains(Parse("xs=abc; datr=x", FormatAuto, nil)[0].Err, "c_user") {
		t.Errorf("missing c_user not reported")
	}
}

func TestTokenProxyFormat(t *testing.T) {
	got := Parse(tokA+"|1.2.3.4:80\n"+ck2+"|1.2.3.4:80\n"+tokB+"|bad\n"+tokC, FormatTokenProxy, nil)
	if got[0].Err != "" || got[0].Proxy != "http://1.2.3.4:80" || got[0].Login != fb.LoginToken {
		t.Errorf("ok line = %+v", got[0])
	}
	if got[1].Err == "" {
		t.Errorf("cookie in token column must fail: %+v", got[1])
	}
	if got[2].Err != errProxy {
		t.Errorf("bad proxy err = %q", got[2].Err)
	}
	if got[3].Err != "" || got[3].Proxy != "" {
		t.Errorf("token only = %+v", got[3])
	}
}

func TestCookieProxyFormatKeepsSemicolons(t *testing.T) {
	got := Parse(ck2+"|socks5://a:b@1.1.1.1:9", FormatCookieProxy, nil)
	if got[0].Err != "" || got[0].Secret != ck2 || got[0].Proxy != "socks5://a:b@1.1.1.1:9" {
		t.Errorf("line = %+v", got[0])
	}
	if Parse(tokA+"|", FormatCookieProxy, nil)[0].Err == "" {
		t.Errorf("token in cookie column must fail")
	}
}

func TestShopAndEmailFormats(t *testing.T) {
	got := Parse("100089441207733|pw|2fa||"+tokA+"|1.2.3.4:80:u:p", FormatShop, nil)
	if got[0].Err != "" || got[0].Login != fb.LoginToken || got[0].UIDHint != "100089441207733" || got[0].Proxy != "http://u:p@1.2.3.4:80" {
		t.Errorf("shop = %+v", got[0])
	}
	got = Parse("a@b.com|pw|"+ck4+"|1.2.3.4:80", FormatEmail, nil)
	if got[0].Err != "" || got[0].Login != fb.LoginCookie || got[0].Secret != ck4 || got[0].Proxy != "http://1.2.3.4:80" {
		t.Errorf("email = %+v", got[0])
	}
}

func TestCustomFormat(t *testing.T) {
	got := Parse("junk\t"+tokA+"\t1.2.3.4:80", FormatCustom, []string{"skip", "token", "proxy"})
	if got[0].Err != "" || got[0].Secret != tokA || got[0].Proxy != "http://1.2.3.4:80" {
		t.Errorf("custom = %+v", got[0])
	}
	got = Parse("x|"+tokA, FormatCustom, []string{"skip", "bogus"})
	if got[0].Err == "" {
		t.Errorf("unknown role must error")
	}
	got = Parse("x|y", FormatCustom, []string{"skip", "uid"})
	if got[0].Err == "" {
		t.Errorf("no token/cookie role must error")
	}
}

// A shop export: uid|pass|2fa|email|emailpass|cookie|token|useragent|proxy
// (9 columns) and wider lines up to the 12-column cap.
func TestCustomWideOrders(t *testing.T) {
	ua := "Mozilla/5.0 (Linux; Android 13; SM-A536E) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Mobile Safari/537.36"
	nine := []string{"100089441207733", "Pass123", "JBSWY3DPEHPK3PXP", "a@b.com", "mailpw", ck2, tokA, ua, "45.86.201.14:8000:u1:p1"}
	roles9 := []string{"uid", "password", "2fa", "email", "password", "cookie", "token", "skip", "proxy"}
	for n := 9; n <= MaxCustomColumns; n++ {
		cells := append([]string{}, nine...)
		roles := append([]string{}, roles9...)
		for len(cells) < n {
			cells = append(cells, "extra")
			roles = append(roles, "skip")
		}
		// The proxy moves to the last column so nothing past column 8 is lost.
		cells[8], cells[n-1] = cells[n-1], cells[8]
		roles[8], roles[n-1] = roles[n-1], roles[8]
		got := Parse(strings.Join(cells, "|"), FormatCustom, roles)
		l := got[0]
		if l.Err != "" || l.Login != fb.LoginToken || l.Secret != tokA || l.Cookie != ck2 || l.Proxy != "http://u1:p1@45.86.201.14:8000" || l.UIDHint != "100072318855102" || !l.UIDSure {
			t.Errorf("%d columns: %+v", n, l)
		}
	}
	// Tabs split the same way.
	got := Parse(strings.Join(nine, "\t"), FormatCustom, roles9)
	if got[0].Err != "" || got[0].Proxy != "http://u1:p1@45.86.201.14:8000" {
		t.Errorf("tab line: %+v", got[0])
	}
}

func TestCustomColumnCap(t *testing.T) {
	roles := make([]string, MaxCustomColumns)
	for i := range roles {
		roles[i] = "skip"
	}
	roles[0] = "token"
	if got := Parse(tokA, FormatCustom, roles); got[0].Err != "" {
		t.Errorf("%d columns must be accepted: %q", MaxCustomColumns, got[0].Err)
	}
	got := Parse(tokA, FormatCustom, append(roles, "skip"))
	if got[0].Err != "Too many columns. Use at most 12." {
		t.Errorf("13 columns: %q", got[0].Err)
	}
	got = Parse("x|"+tokA, FormatCustom, []string{"skip", "bogus"})
	if got[0].Err != `Unknown column "bogus". Use token, cookie, proxy, uid, password, 2fa, email or skip.` {
		t.Errorf("unknown role: %q", got[0].Err)
	}
	// A user agent column has no role of its own: it is not stored.
	if got = Parse(tokA+"|Mozilla/5.0", FormatCustom, []string{"token", "user agent"}); got[0].Err == "" {
		t.Errorf("user agent is not a role")
	}
}

// password, 2fa and email are read past like skip: a value that looks like a
// uid, a proxy, a token or a cookie is never taken from those columns.
func TestCustomSkipLikeRoles(t *testing.T) {
	for _, r := range []string{"password", "2fa", "email", "skip"} {
		for _, v := range []string{"100089441207733", "1.2.3.4:80", "not a proxy:x:y:z:w", tokB, ck4} {
			got := Parse(v+"|"+tokA, FormatCustom, []string{r, "token"})
			l := got[0]
			if l.Err != "" || l.Secret != tokA || l.Cookie != "" || l.Proxy != "" || l.UIDHint != "" {
				t.Errorf("%s=%q: %+v", r, v, l)
			}
		}
	}
	// Only these columns: still no token or cookie.
	if got := Parse("a@b.com|pw|JBSWY3DPEHPK3PXP", FormatCustom, []string{"email", "password", "2fa"}); got[0].Err != "Choose which column holds the token or cookie." {
		t.Errorf("no secret column: %q", got[0].Err)
	}
}

func TestDuplicates(t *testing.T) {
	text := tokA + "\n" + ck2 + "\n" + tokA + "\n" + "100072318855102|" + tokB + "\n" + tokB
	got := Parse(text, FormatAuto, nil)
	if got[2].Err != "Duplicate of line 1" {
		t.Errorf("same token: %q", got[2].Err)
	}
	// A leading digit field is only a guess: it never makes a duplicate.
	if got[3].Err != "" || got[3].UIDSure {
		t.Errorf("guessed uid must not dedupe: %+v", got[3])
	}
	if got[4].Err != "Duplicate of line 4" {
		t.Errorf("same token as line 4: %q", got[4].Err)
	}
	// The same c_user twice is the same account.
	other := strings.Replace(ck2, "xs=41", "xs=42", 1)
	got = Parse(ck2+"\n"+other, FormatAuto, nil)
	if got[1].Err != "Duplicate of line 1" {
		t.Errorf("same c_user: %q", got[1].Err)
	}
}

func TestUIDSureOnlyFromCookie(t *testing.T) {
	for _, c := range []struct {
		in   string
		f    Format
		uid  string
		sure bool
	}{
		{"100089441207733|" + tokA, FormatAuto, "100089441207733", false},
		{"100089441207733|x|y|" + ck2 + "|" + tokA, FormatShop, "100072318855102", true},
		{"100089441207733|x|y||" + tokA, FormatShop, "100089441207733", false},
		{ck4, FormatAuto, "61553208874419", true},
		{tokA + "|" + ck2, FormatAuto, "100072318855102", true},
		{tokA, FormatAuto, "", false},
	} {
		l := Parse(c.in, c.f, nil)[0]
		if l.Err != "" || l.UIDHint != c.uid || l.UIDSure != c.sure {
			t.Errorf("%q (%s) = hint %q sure %v err %q", c.in, c.f, l.UIDHint, l.UIDSure, l.Err)
		}
	}
}

func TestCSVQuotedFields(t *testing.T) {
	for _, in := range []string{`"` + tokA + `","1.2.3.4:80"`, `'` + tokA + `','1.2.3.4:80'`} {
		l := Parse(in, FormatAuto, nil)[0]
		if l.Err != "" || l.Secret != tokA || l.Proxy != "http://1.2.3.4:80" {
			t.Errorf("auto %q = %+v", in, l)
		}
	}
	l := Parse(`"`+tokA+`"|"1.2.3.4:80"`, FormatTokenProxy, nil)[0]
	if l.Err != "" || l.Proxy != "http://1.2.3.4:80" {
		t.Errorf("explicit = %+v", l)
	}
}

func TestPasswordsAreNotProxies(t *testing.T) {
	for _, pw := range []string{"my.pass:1234", "Pass.word:8080", "Jess@2024", "abc@host.com:99", "user:pw@my.host:80"} {
		l := Parse("100089441207733|"+pw+"|"+tokA, FormatAuto, nil)[0]
		if l.Err != "" || l.Proxy != "" {
			t.Errorf("%q misread: %+v", pw, l)
		}
	}
	l := Parse("100089441207733|Jess@2024|JBSWY3DPEHPK3PXP|c_user=100089441207733; xs=7%3Aabc|"+tokA+"|45.86.201.14:8000:u1:p1", FormatAuto, nil)[0]
	if l.Err != "" || l.Proxy != "http://u1:p1@45.86.201.14:8000" || l.Secret != tokA {
		t.Errorf("mockup line 1 = %+v", l)
	}
	for in, want := range map[string]string{
		tokA + "|http://proxy.example.com:8080": "http://proxy.example.com:8080",
		tokA + "|localhost:3128":                "http://localhost:3128",
		tokA + "|u:p@1.2.3.4:80":                "http://u:p@1.2.3.4:80",
		tokA + "|[2001:db8::1]:8080":            "http://[2001:db8::1]:8080",
	} {
		if l := Parse(in, FormatAuto, nil)[0]; l.Proxy != want {
			t.Errorf("%q proxy = %q want %q", in, l.Proxy, want)
		}
	}
	l = Parse(tokA+"|socks5://u:secretpw@host:99999", FormatAuto, nil)[0]
	if l.Err == "" || strings.Contains(l.Err, "secretpw") {
		t.Errorf("err = %q", l.Err)
	}
	if l = Parse(tokA+"|my.host.com:80", FormatTokenProxy, nil)[0]; l.Err != "" || l.Proxy != "http://my.host.com:80" {
		t.Errorf("explicit hostname proxy = %+v", l)
	}
}

// Auto mode reads a host-name proxy without a scheme only in the four-part
// host:port:user:pass form; every shorter or "@" form stays a password.
func TestAutoHostNameProxy(t *testing.T) {
	const ck = "c_user=100089441207733; xs=7%3Aabc"
	l := Parse("100089441207733|pw|"+ck+"|"+tokA+"||sp01-vn114.example-proxy.com:10860:u:p", FormatAuto, nil)[0]
	if l.Err != "" || l.Proxy != "http://u:p@sp01-vn114.example-proxy.com:10860" || l.Secret != tokA || l.Cookie != ck {
		t.Errorf("appended hostname proxy = %+v", l)
	}
	l = Parse("100089441207733|pw|"+ck+"|"+tokA+"|sp01-vn114.example-proxy.com:10860:u:p", FormatAuto, nil)[0]
	if l.Proxy != "http://u:p@sp01-vn114.example-proxy.com:10860" {
		t.Errorf("hostname proxy after token = %+v", l)
	}
	for _, f := range []string{
		"my.pass:1234", "Jess@2024", "abc@host.com:99", "user:pw@my.host:80",
		"my.host.com:80",           // two parts: could be a password
		"my.host.com:80:u",         // three parts
		"my.host.com:99999:u:p",    // port out of range
		"my.host.c0m:80:u:p",       // TLD must be letters
		"my.host.c:80:u:p",         // TLD of one letter
		"localhostish:80:u:p",      // no dot
		"my_host.com:80:u:p",       // underscore
		"a@my.host.com:80:u:p",     // "@"
		"my.host.com:80::p",        // empty user
		"my.host.com:80:u:p:extra", // five parts
	} {
		l := Parse("100089441207733|"+f+"|"+tokA, FormatAuto, nil)[0]
		if l.Err != "" || l.Proxy != "" {
			t.Errorf("%q misread: %+v", f, l)
		}
	}
	if l := Parse(tokA+"|socks5://sp01.example-proxy.com:1080", FormatAuto, nil)[0]; l.Proxy != "socks5://sp01.example-proxy.com:1080" {
		t.Errorf("scheme hostname proxy = %+v", l)
	}
}
