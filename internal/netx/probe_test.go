package netx

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// setProbe points the probe at test endpoints for one test.
func setProbe(t *testing.T, ips []string, fb, country string, try time.Duration) {
	t.Helper()
	oldIPs, oldFB, oldC, oldTry, oldFBTry := probeIPURLs, probeFBURL, probeCountryURL, probeTry, probeFBTry
	probeIPURLs, probeFBURL, probeCountryURL, probeTry, probeFBTry = ips, fb, country, try, 2*try
	t.Cleanup(func() {
		probeIPURLs, probeFBURL, probeCountryURL, probeTry, probeFBTry = oldIPs, oldFB, oldC, oldTry, oldFBTry
	})
}

// hits counts requests per path.
type hits struct{ m map[string]*atomic.Int32 }

func newHits(paths ...string) *hits {
	h := &hits{m: map[string]*atomic.Int32{}}
	for _, p := range paths {
		h.m[p] = &atomic.Int32{}
	}
	return h
}

func (h *hits) add(p string) {
	if c, ok := h.m[p]; ok {
		c.Add(1)
	}
}

func (h *hits) n(p string) int32 { return h.m[p].Load() }

func TestProbeJSON(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ip", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"ip":"9.9.9.9"}`)) })
	mux.HandleFunc("/c/9.9.9.9/country/", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("vn\n")) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	setProbe(t, []string{srv.URL + "/ip"}, srv.URL+"/fb", srv.URL+"/c/", time.Second)

	res, err := Probe(context.Background(), ProxySpec{})
	if err != nil {
		t.Fatal(err)
	}
	if res.IP != "9.9.9.9" || res.Country != "VN" || res.Latency <= 0 {
		t.Fatalf("unexpected result %+v", res)
	}
}

// A service the provider blocks (502) or replaces by a block page is
// skipped; the next one that answers with an IP wins and later ones are
// not asked.
func TestProbeSkipsBlockedServices(t *testing.T) {
	h := newHits("/a", "/b", "/c", "/d", "/fb")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.add(r.URL.Path)
		switch r.URL.Path {
		case "/a":
			w.WriteHeader(http.StatusBadGateway)
		case "/b":
			w.Write([]byte("<html>Access denied</html>"))
		case "/c":
			w.Write([]byte("203.0.113.9\n"))
		case "/country/203.0.113.9/country/":
			w.Write([]byte("DE"))
		default:
			w.Write([]byte("8.8.8.8"))
		}
	}))
	defer srv.Close()
	setProbe(t, []string{srv.URL + "/a", srv.URL + "/b", srv.URL + "/c", srv.URL + "/d"}, srv.URL+"/fb", srv.URL+"/country/", time.Second)

	res, err := Probe(context.Background(), ProxySpec{})
	if err != nil || res.IP != "203.0.113.9" || res.Country != "DE" {
		t.Fatalf("got %+v, %v", res, err)
	}
	if h.n("/a") != 1 || h.n("/b") != 1 || h.n("/c") != 1 || h.n("/d") != 0 || h.n("/fb") != 0 {
		t.Fatalf("hits a=%d b=%d c=%d d=%d fb=%d", h.n("/a"), h.n("/b"), h.n("/c"), h.n("/d"), h.n("/fb"))
	}
}

// The Cloudflare trace gives the IP and the country in one answer.
func TestProbeCloudflareTrace(t *testing.T) {
	var country atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/country/") {
			country.Add(1)
		}
		w.Write([]byte("fl=12f1\nh=www.cloudflare.com\nip=2001:db8::5\nts=1.2\nloc=FR\nwarp=off\n"))
	}))
	defer srv.Close()
	setProbe(t, []string{srv.URL + "/trace"}, srv.URL+"/fb", srv.URL+"/country/", time.Second)

	res, err := Probe(context.Background(), ProxySpec{})
	if err != nil || res.IP != "2001:db8::5" || res.Country != "FR" || country.Load() != 0 {
		t.Fatalf("got %+v, %v (country lookups %d)", res, err, country.Load())
	}
}

// fakeProxy is an HTTP proxy that answers CONNECT with connectStatus and
// plain requests (absolute URLs) with 200, counting both.
func fakeProxy(t *testing.T, connectStatus int) (ProxySpec, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		if r.Method == http.MethodConnect {
			w.WriteHeader(connectStatus)
			return
		}
		w.Write([]byte("<html>facebook</html>"))
	}))
	t.Cleanup(srv.Close)
	p, err := ParseProxy(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	return p, &n
}

// The real-run case: the provider blocks every IP service (502 on CONNECT)
// but Facebook answers through the proxy, so the proxy works with an
// unknown IP.
func TestProbeFacebookOnly(t *testing.T) {
	p, n := fakeProxy(t, http.StatusBadGateway)
	setProbe(t, []string{"https://ip1.example/", "https://ip2.example/", "https://ip3.example/"}, "http://fb.example/", "https://country.example/", time.Second)

	res, err := Probe(context.Background(), p)
	if err != nil || res.IP != UnknownIP || res.Country != "" {
		t.Fatalf("got %+v, %v", res, err)
	}
	if n.Load() != 4 {
		t.Fatalf("proxy saw %d requests, want 3 IP services + Facebook", n.Load())
	}
}

// When nothing answers, the Facebook failure is returned.
func TestProbeAllFail(t *testing.T) {
	p, _ := fakeProxy(t, http.StatusBadGateway)
	setProbe(t, []string{"https://ip1.example/", "https://ip2.example/"}, "https://fb.example/", "https://country.example/", time.Second)

	_, err := Probe(context.Background(), p)
	var pe *ProxyError
	if !errors.As(err, &pe) || pe.Status != http.StatusBadGateway {
		t.Fatalf("err = %v", err)
	}
}

// A proxy that refuses the login is asked once, not once per service.
func TestProbeLoginRefusedOnce(t *testing.T) {
	p, n := fakeProxy(t, http.StatusProxyAuthRequired)
	setProbe(t, []string{"https://ip1.example/", "https://ip2.example/", "https://ip3.example/"}, "https://fb.example/", "https://country.example/", time.Second)

	_, err := Probe(context.Background(), p)
	var pe *ProxyError
	if !errors.As(err, &pe) || pe.Status != http.StatusProxyAuthRequired {
		t.Fatalf("err = %v", err)
	}
	if n.Load() != 1 {
		t.Fatalf("proxy asked %d times", n.Load())
	}
}

// A proxy that cannot be reached fails at once.
func TestProbeDeadProxyFailsAtOnce(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().(*net.TCPAddr)
	l.Close()
	setProbe(t, []string{"https://ip1.example/", "https://ip2.example/"}, "https://fb.example/", "https://country.example/", 2*time.Second)
	_, err = Probe(context.Background(), ProxySpec{Scheme: "http", Host: "127.0.0.1", Port: addr.Port})
	if err == nil || !proxyDown(err) || !IsNetFailure(err) {
		t.Fatalf("err = %v", err)
	}
}

// A service that times out skips the other services: Facebook decides.
func TestProbeTimeoutSkipsToFacebook(t *testing.T) {
	h := newHits("/slow", "/next", "/fb")
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.add(r.URL.Path)
		if r.URL.Path == "/slow" {
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		if r.URL.Path == "/fb" {
			time.Sleep(300 * time.Millisecond) // slower than one IP try, within the Facebook limit
		}
		w.Write([]byte("1.2.3.4"))
	}))
	defer srv.Close()
	defer close(release)
	setProbe(t, []string{srv.URL + "/slow", srv.URL + "/next"}, srv.URL+"/fb", srv.URL+"/country/", 200*time.Millisecond)

	res, err := Probe(context.Background(), ProxySpec{})
	if err != nil || res.IP != UnknownIP {
		t.Fatalf("got %+v, %v", res, err)
	}
	if h.n("/next") != 0 || h.n("/fb") != 1 {
		t.Fatalf("hits next=%d fb=%d", h.n("/next"), h.n("/fb"))
	}
}

func TestParseIPEcho(t *testing.T) {
	for in, want := range map[string][2]string{
		`{"ip":"9.9.9.9"}`:                    {"9.9.9.9", ""},
		"9.9.9.9\n":                           {"9.9.9.9", ""},
		"2001:db8::1":                         {"2001:db8::1", ""},
		"fl=1\nip=1.2.3.4\nloc=us\n":          {"1.2.3.4", "US"},
		"ip=1.2.3.4\nloc=XX":                  {"1.2.3.4", ""},
		"<html>blocked</html>":                {"", ""},
		`{"ip":"not-an-ip"}`:                  {"", ""},
		"":                                    {"", ""},
		"fl=1\nip=1.2.3.4.5\nloc=US":          {"", ""},
		"Your IP is 1.2.3.4, have a nice day": {"", ""},
	} {
		ip, cc := parseIPEcho([]byte(in))
		if ip != want[0] || cc != want[1] {
			t.Errorf("%q = %q %q, want %q %q", in, ip, cc, want[0], want[1])
		}
	}
}
