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

// UnknownIP is the ProbeResult.IP of a proxy that reaches Facebook but
// whose exit IP no lookup service would tell.
const UnknownIP = "unknown"

// Probe endpoints are variables so tests can redirect them.
var (
	// probeIPURLs are IP-echo services tried in order: proxy providers often
	// block one of them (a 502 on CONNECT) while the rest of the web works.
	probeIPURLs = []string{
		"https://api64.ipify.org?format=json",
		"https://ifconfig.me/ip",
		"https://icanhazip.com",
		"https://www.cloudflare.com/cdn-cgi/trace",
	}
	// probeFBURL is asked when no IP service answers: Facebook answering
	// through the proxy is what the accounts need.
	probeFBURL      = "https://www.facebook.com/"
	probeCountryURL = "https://ipapi.co/" // + ip + "/country/"
	// probeTry is the time limit of each IP-service request; probeFBTry
	// that of the Facebook check, which decides for slow proxies.
	probeTry   = 4 * time.Second
	probeFBTry = 10 * time.Second
)

// Probe checks the exit IP (and, best effort, country) seen through p. The
// IP services are tried in order; when none answers but Facebook does, the
// proxy works and IP is UnknownIP. A proxy that cannot be reached or
// refuses the login fails at once, and a service that times out skips
// straight to the Facebook check, so a dead proxy costs at most two tries.
func Probe(ctx context.Context, p ProxySpec) (ProbeResult, error) {
	c := NewClient(p, probeTry)
	for _, u := range probeIPURLs {
		start := time.Now()
		body, err := get(ctx, c, u)
		if err != nil {
			if ctx.Err() != nil || proxyDown(err) {
				return ProbeResult{}, err
			}
			if isTimeout(err) {
				break
			}
			continue
		}
		ip, cc := parseIPEcho(body)
		if ip == "" {
			continue // e.g. the provider's HTML block page
		}
		res := ProbeResult{IP: ip, Country: cc, Latency: time.Since(start)}
		if res.Country == "" {
			if b, err := get(ctx, c, probeCountryURL+ip+"/country/"); err == nil {
				res.Country = countryCode(string(b))
			}
		}
		return res, nil
	}
	start := time.Now()
	if err := reach(ctx, c, probeFBURL); err != nil {
		return ProbeResult{}, err
	}
	return ProbeResult{IP: UnknownIP, Latency: time.Since(start)}, nil
}

// proxyDown reports a failure of the proxy itself (not of one site behind
// it): the proxy could not be reached or refused the login.
func proxyDown(err error) bool {
	var pe *ProxyError
	if errors.As(err, &pe) {
		return pe.Status == http.StatusProxyAuthRequired
	}
	var op *net.OpError
	if errors.As(err, &op) {
		switch op.Op {
		case "proxyconnect": // HTTP proxy: dialing or talking to it failed
			return true
		case "socks connect":
			var dial *net.OpError
			return errors.As(op.Err, &dial) || isTimeout(op.Err) ||
				(op.Err != nil && strings.Contains(strings.ToLower(op.Err.Error()), "authentication"))
		}
	}
	return false
}

func isTimeout(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// parseIPEcho reads the IP (and country, when given) from an IP service
// answer: JSON {"ip":...}, a Cloudflare trace (ip= and loc= lines) or the
// bare address. Anything that is not an IP address gives "".
func parseIPEcho(body []byte) (ip, country string) {
	t := strings.TrimSpace(string(body))
	switch {
	case strings.HasPrefix(t, "{"):
		var v struct {
			IP string `json:"ip"`
		}
		if json.Unmarshal([]byte(t), &v) == nil {
			ip = v.IP
		}
	case strings.HasPrefix(t, "ip=") || strings.Contains(t, "\nip="):
		for _, line := range strings.Split(t, "\n") {
			k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
			switch k {
			case "ip":
				ip = v
			case "loc":
				country = countryCode(v)
			}
		}
	default:
		ip = t
	}
	ip = strings.TrimSpace(ip)
	if net.ParseIP(ip) == nil {
		return "", ""
	}
	return ip, country
}

// countryCode returns a two-letter country code in upper case, or "".
func countryCode(s string) string {
	cc := strings.ToUpper(strings.TrimSpace(s))
	if len(cc) != 2 || cc[0] < 'A' || cc[0] > 'Z' || cc[1] < 'A' || cc[1] > 'Z' || cc == "XX" {
		return ""
	}
	return cc
}

// reach reports whether u answers through c within probeFBTry: any HTTP
// response counts (redirects are not followed), a proxy refusal does not.
func reach(ctx context.Context, c *http.Client, u string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	nc := *c
	nc.Timeout = probeFBTry
	nc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := nc.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if IsProxyRejection(resp) {
		return &ProxyError{Status: resp.StatusCode}
	}
	return nil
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
