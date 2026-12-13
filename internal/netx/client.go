package netx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/proxy"
)

// NewClient builds an HTTP client routed through p (direct when p is zero).
// Cookie jar is off, keep-alive is on, TLS uses defaults.
func NewClient(p ProxySpec, timeout time.Duration) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	if !p.IsDirect() {
		switch p.Scheme {
		case "socks5":
			var auth *proxy.Auth
			if p.User != "" || p.Pass != "" {
				auth = &proxy.Auth{User: p.User, Password: p.Pass}
			}
			d, err := proxy.SOCKS5("tcp", net.JoinHostPort(p.Host, strconv.Itoa(p.Port)), auth, &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second})
			if err != nil {
				// Never fall back to a direct connection when the proxy setup fails.
				tr.DialContext = func(context.Context, string, string) (net.Conn, error) { return nil, err }
			} else {
				if cd, ok := d.(proxy.ContextDialer); ok {
					tr.DialContext = cd.DialContext
				} else {
					tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
						return d.Dial(network, addr)
					}
				}
			}
		default:
			tr.Proxy = http.ProxyURL(p.url())
			tr.OnProxyConnectResponse = func(_ context.Context, _ *url.URL, _ *http.Request, res *http.Response) error {
				if res.StatusCode != http.StatusOK {
					return &ProxyError{Status: res.StatusCode}
				}
				return nil
			}
		}
	}
	return &http.Client{Transport: tr, Timeout: timeout}
}

// ProbeResult is the outcome of a proxy test.
type ProbeResult struct {
	IP, Country string
	Latency     time.Duration
}

// Probe URLs are variables so tests can redirect them.
var (
	probeIPURL      = "https://api.ipify.org?format=json"
	probeCountryURL = "https://ipapi.co/" // + ip + "/country/"
)

// Probe checks the exit IP (and, best effort, country) seen through p.
func Probe(ctx context.Context, p ProxySpec) (ProbeResult, error) {
	c := NewClient(p, 15*time.Second)
	start := time.Now()
	body, err := get(ctx, c, probeIPURL)
	if err != nil {
		return ProbeResult{}, err
	}
	lat := time.Since(start)
	var v struct {
		IP string `json:"ip"`
	}
	if err := json.Unmarshal(body, &v); err != nil || v.IP == "" {
		return ProbeResult{}, errors.New("unexpected IP lookup response")
	}
	res := ProbeResult{IP: v.IP, Latency: lat}
	if b, err := get(ctx, c, probeCountryURL+v.IP+"/country/"); err == nil {
		if cc := strings.TrimSpace(string(b)); len(cc) == 2 {
			res.Country = strings.ToUpper(cc)
		}
	}
	return res, nil
}

func get(ctx context.Context, c *http.Client, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("unexpected status " + resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4096))
}
