package netx

import (
	"context"
	"errors"
	"net"
	"regexp"
	"strconv"
	"testing"
)

func TestParseProxy(t *testing.T) {
	cases := []struct {
		in      string
		want    ProxySpec
		wantErr bool
	}{
		{"1.2.3.4:8080", ProxySpec{"http", "1.2.3.4", 8080, "", ""}, false},
		{"1.2.3.4:8080:u:p", ProxySpec{"http", "1.2.3.4", 8080, "u", "p"}, false},
		{"u:p@1.2.3.4:8080", ProxySpec{"http", "1.2.3.4", 8080, "u", "p"}, false},
		{"socks5://u:p@h.example:1080", ProxySpec{"socks5", "h.example", 1080, "u", "p"}, false},
		{"http://1.2.3.4:3128", ProxySpec{"http", "1.2.3.4", 3128, "", ""}, false},
		{"1.2.3.4:8080:user:pa:ss", ProxySpec{"http", "1.2.3.4", 8080, "user", "pa:ss"}, false},
		{"user:p@ss@1.2.3.4:80", ProxySpec{"http", "1.2.3.4", 80, "user", "p@ss"}, false},
		{"[2001:db8::1]:8080", ProxySpec{"http", "2001:db8::1", 8080, "", ""}, false},
		{"", ProxySpec{}, false},
		{"http://u:p@h.example:80/", ProxySpec{"http", "h.example", 80, "u", "p"}, false},
		{"abc", ProxySpec{}, true},
		{"1.2.3.4:99999", ProxySpec{}, true},
		{"ftp://x:1", ProxySpec{}, true},
	}
	for _, c := range cases {
		got, err := ParseProxy(c.in)
		if (err != nil) != c.wantErr {
			t.Errorf("ParseProxy(%q) err=%v wantErr=%v", c.in, err, c.wantErr)
			continue
		}
		if err == nil && got != c.want {
			t.Errorf("ParseProxy(%q) = %+v, want %+v", c.in, got, c.want)
		}
		if err == nil {
			again, err := ParseProxy(got.String())
			if err != nil || again != got {
				t.Errorf("round trip %q -> %q = %+v, %v", c.in, got.String(), again, err)
			}
		}
	}
}

func TestProxySpecStringLabel(t *testing.T) {
	var zero ProxySpec
	if !zero.IsDirect() || zero.String() != "" || zero.Label() != "Direct" {
		t.Fatalf("zero value should be direct: %q %q", zero.String(), zero.Label())
	}
	p, _ := ParseProxy("1.2.3.4:8080:u:p")
	if p.IsDirect() || p.String() != "http://u:p@1.2.3.4:8080" || p.Label() != "1.2.3.4" {
		t.Fatalf("unexpected: %q %q", p.String(), p.Label())
	}
	v6, _ := ParseProxy("[2001:db8::1]:8080")
	if v6.String() != "http://[2001:db8::1]:8080" {
		t.Fatalf("ipv6 string: %q", v6.String())
	}
}

func TestIsNetFailure(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	_, err = net.Dial("tcp", addr)
	if !IsNetFailure(err) {
		t.Errorf("closed port dial should be a net failure: %v", err)
	}
	if !IsNetFailure(context.DeadlineExceeded) {
		t.Error("DeadlineExceeded should be a net failure")
	}
	if IsNetFailure(errors.New("x")) || IsNetFailure(nil) {
		t.Error("plain error / nil must not be a net failure")
	}
}

func TestPickBrowserUA(t *testing.T) {
	ua := PickBrowserUA(nil)
	if ua == "" {
		t.Fatal("empty UA")
	}
	// Every UA is a reduced Chrome-on-Windows UA of a current major.
	re := regexp.MustCompile(`^Mozilla/5\.0 \(Windows NT 10\.0; Win64; x64\) AppleWebKit/537\.36 \(KHTML, like Gecko\) Chrome/(\d+)\.0\.0\.0 Safari/537\.36$`)
	seen := map[int]bool{}
	for _, u := range uaPool {
		m := re.FindStringSubmatch(u)
		if m == nil {
			t.Fatalf("bad UA %q", u)
		}
		v, _ := strconv.Atoi(m[1])
		if v < 142 || v > 147 {
			t.Fatalf("UA major %d outside 142-147", v)
		}
		seen[v] = true
	}
	if len(seen) != 6 {
		t.Fatalf("majors %v, want 142-147", seen)
	}
}
