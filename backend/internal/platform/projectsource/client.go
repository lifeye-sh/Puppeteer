// Package projectsource retrieves immutable build artifacts. It does not run
// source code, trigger builds, or grant access to projects or credentials.
package projectsource

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"path"
	"strings"
	"time"
)

var (
	ErrInvalid  = errors.New("invalid source artifact selection")
	ErrRemote   = errors.New("source request failed")
	ErrEvidence = errors.New("source build evidence mismatch")
)

const MaxArtifactBytes = 32 << 20
const maxMetadata = 1 << 20

type Client struct {
	base                  *url.URL
	http                  *http.Client
	kind, username, token string
	close                 func()
}

func endpoint(raw string, private bool) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || u.RawPath != "" || strings.ContainsAny(raw, "\r\n\t\\") || strings.Contains(u.Hostname(), "%") {
		return nil, ErrInvalid
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && private) {
		return nil, ErrInvalid
	}
	if u.Path != "" && path.Clean(u.Path) != strings.TrimSuffix(u.Path, "/") && u.Path != "/" {
		return nil, ErrInvalid
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u, nil
}
func allowedAddress(ip net.IP, private, plain bool) bool {
	if ip == nil || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return false
	}
	local := ip.IsPrivate() || ip.IsLoopback()
	if plain {
		return private && local
	}
	return ip.IsGlobalUnicast() && !local || private && local
}
func transport(private bool, plain bool) *http.Transport {
	t := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 20 * time.Second, MaxResponseHeaderBytes: 32 << 10, DisableCompression: true, MaxConnsPerHost: 2, IdleConnTimeout: time.Second}
	t.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, ErrRemote
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil || len(ips) == 0 || len(ips) > 16 {
			return nil, ErrRemote
		}
		for _, ip := range ips {
			if ip.Zone != "" || !allowedAddress(ip.IP, private, plain) {
				return nil, ErrRemote
			}
		}
		for _, ip := range ips {
			c, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(ip.IP.String(), port))
			if err == nil {
				return c, nil
			}
			if ctx.Err() != nil {
				break
			}
		}
		return nil, ErrRemote
	}
	return t
}
func newClient(raw, kind, username, token string, private bool) (*Client, error) {
	u, err := endpoint(raw, private)
	if err != nil || len(token) > 16384 || strings.ContainsAny(token, "\r\n\x00") || strings.ContainsAny(username, ":\r\n\x00") || len(username) > 256 {
		return nil, ErrInvalid
	}
	t := transport(private, u.Scheme == "http")
	jar, _ := cookiejar.New(nil)
	return &Client{base: u, kind: kind, username: username, token: token, http: &http.Client{Transport: t, Jar: jar, Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, close: t.CloseIdleConnections}, nil
}
func NewGitHub(token string) (*Client, error) {
	return newClient("https://api.github.com", "github", "", token, false)
}

// Jenkins endpoints and private-network permission must come from trusted
// administrator configuration, never directly from an artifact import request.
// Use an API token; password/crumb-based build submission is not implemented.
func NewJenkins(base, username, token string, allowPrivate bool) (*Client, error) {
	if username == "" || token == "" {
		return nil, ErrInvalid
	}
	return newClient(base, "jenkins", username, token, allowPrivate)
}
func (c *Client) Close() {
	if c != nil && c.close != nil {
		c.close()
	}
}
func (c *Client) get(ctx context.Context, route string, limit int64, redirect bool) ([]byte, error) {
	u := *c.base
	u.Path += route
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, ErrRemote
	}
	c.authorizeRequest(req)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, ErrRemote
	}
	defer res.Body.Close()
	if redirect && res.StatusCode == http.StatusFound {
		location, err := res.Location()
		if err != nil || location.Scheme != "https" || location.User != nil || location.Fragment != "" || len(location.String()) > 16384 {
			return nil, ErrRemote
		}
		// Signed download URLs never inherit source credentials. DNS is checked
		// and pinned again, with private/loopback/link-local destinations denied.
		t := transport(false, false)
		defer t.CloseIdleConnections()
		client := &http.Client{Transport: t, Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, location.String(), nil)
		if err != nil {
			return nil, ErrRemote
		}
		download, err := client.Do(req)
		if err != nil {
			return nil, ErrRemote
		}
		defer download.Body.Close()
		return read(download, limit)
	}
	return read(res, limit)
}
func (c *Client) authorizeRequest(req *http.Request) {
	if c.kind == "github" {
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2026-03-10")
		if c.token != "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
		return
	}
	req.Header.Set("Accept", "application/json")
	req.SetBasicAuth(c.username, c.token)
}
func read(res *http.Response, limit int64) ([]byte, error) {
	if res.StatusCode != http.StatusOK || res.ContentLength > limit || res.Header.Get("Content-Encoding") != "" {
		return nil, ErrRemote
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(raw) == 0 || int64(len(raw)) > limit {
		return nil, ErrRemote
	}
	return raw, nil
}
