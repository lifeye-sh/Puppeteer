package projectprocess

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const maxHealthBody = 16 << 10

type Health struct {
	Kind           string // tcp or http; never execute a shell probe
	Port           int
	Path           string
	TLS            bool
	ExpectedStatus int
	// Optional exact response digest, useful for checking application/version
	// evidence. A status/port alone does not prove which process owns the socket.
	BodySHA256 string
	Timeout    time.Duration
	Interval   time.Duration
	Attempts   int
}

func (h Health) valid() bool {
	if h.Port < 1 || h.Port > 65535 || h.Timeout < time.Millisecond || h.Timeout > time.Minute || h.Interval < time.Millisecond || h.Interval > 5*time.Minute || h.Attempts < 1 || h.Attempts > 60 {
		return false
	}
	if h.Kind == "tcp" {
		return h.Path == "" && !h.TLS && h.ExpectedStatus == 0 && h.BodySHA256 == ""
	}
	if h.Kind != "http" || h.ExpectedStatus < 200 || h.ExpectedStatus > 399 || len(h.Path) > 2048 || !strings.HasPrefix(h.Path, "/") || strings.HasPrefix(h.Path, "//") || strings.ContainsAny(h.Path, "\\?#") || strings.IndexFunc(h.Path, unicode.IsSpace) >= 0 || strings.IndexFunc(h.Path, unicode.IsControl) >= 0 {
		return false
	}
	u, err := url.ParseRequestURI(h.Path)
	if err != nil || u.Host != "" || u.Scheme != "" || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 {
		return false
	}
	if h.BodySHA256 != "" {
		b, err := hex.DecodeString(h.BodySHA256)
		if err != nil || len(b) != sha256.Size || strings.ToLower(h.BodySHA256) != h.BodySHA256 {
			return false
		}
	}
	return true
}

func (h Health) Validate() error {
	if !h.valid() {
		return ErrInvalid
	}
	return nil
}

// WaitHealthy probes only IPv4 loopback on the executing host. It does not use
// proxies, DNS or redirects, and never returns response bodies or raw errors.
func WaitHealthy(ctx context.Context, h Health) error {
	return WaitHealthyHost(ctx, h, "")
}

// WaitHealthyHost sends the virtual host to an HTTP server on loopback.
// No supplied name is passed to DNS or used as the TCP destination.
func WaitHealthyHost(ctx context.Context, h Health, host string) error {
	if !h.valid() {
		return ErrInvalid
	}
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(h.Port))
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10}
	if host != "" && h.TLS {
		transport.TLSClientConfig = &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for attempt := 0; attempt < h.Attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		probe, cancel := context.WithTimeout(ctx, h.Timeout)
		ok := false
		if h.Kind == "tcp" {
			conn, err := (&net.Dialer{}).DialContext(probe, "tcp4", address)
			if err == nil {
				conn.Close()
				ok = true
			}
		} else {
			scheme := "http"
			if h.TLS {
				scheme = "https"
			}
			req, err := http.NewRequestWithContext(probe, http.MethodGet, scheme+"://"+address+h.Path, nil)
			if err == nil {
				if host != "" {
					req.Host = net.JoinHostPort(host, strconv.Itoa(h.Port))
				}
				resp, err := client.Do(req)
				if err == nil {
					body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxHealthBody+1))
					resp.Body.Close()
					ok = readErr == nil && len(body) <= maxHealthBody && resp.StatusCode == h.ExpectedStatus
					if ok && h.BodySHA256 != "" {
						sum := sha256.Sum256(body)
						ok = hex.EncodeToString(sum[:]) == h.BodySHA256
					}
				}
			}
		}
		cancel()
		if err := ctx.Err(); err != nil {
			return err
		}
		if ok {
			return nil
		}
		if attempt+1 < h.Attempts {
			timer := time.NewTimer(h.Interval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
	return ErrHealth
}
