// Package netx provides proxy parsing, HTTP clients and browser user agents.
package netx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// ProxySpec describes an outbound proxy. The zero value means a direct connection.
type ProxySpec struct {
	Scheme, Host string // Scheme is "http" or "socks5"
	Port         int
	User, Pass   string
}

// IsDirect reports whether no proxy is used.
func (p ProxySpec) IsDirect() bool { return p.Host == "" }

// String returns the canonical form scheme://user:pass@host:port, or "" for direct.
func (p ProxySpec) String() string {
	if p.IsDirect() {
		return ""
	}
	return p.url().String()
}

// Label is a short display name: "Direct" or the host.
func (p ProxySpec) Label() string {
	if p.IsDirect() {
		return "Direct"
	}
	return p.Host
}

func (p ProxySpec) url() *url.URL {
	u := &url.URL{Scheme: p.Scheme, Host: net.JoinHostPort(p.Host, strconv.Itoa(p.Port))}
	if p.User != "" || p.Pass != "" {
		u.User = url.UserPassword(p.User, p.Pass)
	}
	return u
}

// ParseProxy parses host:port, host:port:user:pass, user:pass@host:port and
// scheme://[user:pass@]host:port. An empty string yields the direct spec.
func ParseProxy(s string) (ProxySpec, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return ProxySpec{}, nil
	}
	spec := ProxySpec{Scheme: "http"}
	if i := strings.Index(s, "://"); i >= 0 {
		spec.Scheme = strings.ToLower(s[:i])
		if spec.Scheme != "http" && spec.Scheme != "socks5" {
			return ProxySpec{}, fmt.Errorf("unsupported proxy scheme %q", spec.Scheme)
		}
		s = s[i+3:]
	}
	hostPort, auth := s, ""
	if i := strings.LastIndex(s, "@"); i >= 0 {
		auth, hostPort = s[:i], s[i+1:]
		u, p, _ := strings.Cut(auth, ":")
		spec.User, spec.Pass = u, p
		auth = ""
	}
	var host, portStr string
	switch {
	case strings.HasPrefix(hostPort, "["):
		end := strings.Index(hostPort, "]")
		if end < 0 || end+1 >= len(hostPort) || hostPort[end+1] != ':' {
			return ProxySpec{}, errors.New("invalid IPv6 proxy address")
		}
		host = hostPort[1:end]
		rest := hostPort[end+2:]
		portStr, auth, _ = strings.Cut(rest, ":")
	default:
		parts := strings.SplitN(hostPort, ":", 4)
		if len(parts) < 2 || len(parts) == 3 {
			return ProxySpec{}, errors.New("proxy must look like host:port or host:port:user:pass")
		}
		host, portStr = parts[0], parts[1]
		if len(parts) == 4 {
			auth = parts[2] + ":" + parts[3]
		}
	}
	if auth != "" {
		if spec.User != "" || spec.Pass != "" {
			return ProxySpec{}, errors.New("credentials given twice")
		}
		spec.User, spec.Pass, _ = strings.Cut(auth, ":")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return ProxySpec{}, fmt.Errorf("invalid proxy port %q", portStr)
	}
	if host == "" {
		return ProxySpec{}, errors.New("empty proxy host")
	}
	spec.Host, spec.Port = host, port
	return spec, nil
}

// IsNetFailure reports whether err is a transport-level failure (timeout,
// refused/reset connection, DNS, proxy dial/connect). It never inspects text.
func IsNetFailure(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	return false
}
