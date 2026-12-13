package netx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClientUsesHTTPProxy(t *testing.T) {
	seen := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Host
		w.Write([]byte("ok"))
	}))
	defer srv.Close()
	p, err := ParseProxy(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := NewClient(p, 5*time.Second).Get("http://example.invalid/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := <-seen; got != "example.invalid" {
		t.Fatalf("proxy saw host %q", got)
	}
}

func TestClientDirectNoJar(t *testing.T) {
	c := NewClient(ProxySpec{}, time.Second)
	if c.Jar != nil || c.Timeout != time.Second {
		t.Fatalf("jar=%v timeout=%v", c.Jar, c.Timeout)
	}
}

func TestProbe(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ip", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"ip":"9.9.9.9"}`))
	})
	mux.HandleFunc("/c/9.9.9.9/country/", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("VN\n"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	oldIP, oldC := probeIPURL, probeCountryURL
	probeIPURL, probeCountryURL = srv.URL+"/ip", srv.URL+"/c/"
	defer func() { probeIPURL, probeCountryURL = oldIP, oldC }()

	res, err := Probe(context.Background(), ProxySpec{})
	if err != nil {
		t.Fatal(err)
	}
	if res.IP != "9.9.9.9" || res.Country != "VN" || res.Latency <= 0 {
		t.Fatalf("unexpected result %+v", res)
	}
}
