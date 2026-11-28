package projecttraffic

import (
	"context"
	"errors"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Endpoints are supplied by the operator on the router host only.
type Upstream struct {
	URL        string `json:"url"`
	HealthPath string `json:"healthPath"`
	Artifact   string `json:"artifactSha256"`
}
type bucket struct{ second, requests, failures, maxMS int64 }
type Router struct {
	mu          sync.Mutex
	blue, green *httputil.ReverseProxy
	client      *http.Client
	origins     [2]Upstream
	current     Command
	deadline    time.Time
	counter     int
	buckets     [60]bucket
}

func NewRouter(blue, green Upstream) (*Router, error) {
	if blue.URL == green.URL {
		return nil, ErrConfiguration
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.ResponseHeaderTimeout = 30 * time.Second
	r := &Router{origins: [2]Upstream{blue, green}, client: &http.Client{Transport: transport, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	proxies := []**httputil.ReverseProxy{&r.blue, &r.green}
	for i, up := range r.origins {
		u, e := url.Parse(up.URL)
		if e != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || !digest(up.Artifact) {
			return nil, ErrConfiguration
		}
		health, e := url.ParseRequestURI(up.HealthPath)
		if e != nil || !strings.HasPrefix(up.HealthPath, "/") || strings.HasPrefix(up.HealthPath, "//") || health.IsAbs() {
			return nil, ErrConfiguration
		}
		proxy := &httputil.ReverseProxy{Transport: transport, Rewrite: func(pr *httputil.ProxyRequest) { pr.SetURL(u); pr.SetXForwarded() }}
		if i == 1 {
			proxy.Transport = &recordingTransport{transport, r}
		}
		*proxies[i] = proxy
	}
	return r, nil
}

type sampleKey struct{}
type recordingTransport struct {
	transport http.RoundTripper
	router    *Router
}

func (t *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	start := time.Now()
	resp, err := t.transport.RoundTrip(req)
	v, _ := req.Context().Value(sampleKey{}).(int64)
	t.router.record(v, time.Now(), time.Since(start).Milliseconds(), err != nil || resp.StatusCode >= 500)
	return resp, err
}
func (r *Router) record(version int64, now time.Time, ms int64, failed bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current.Version != version {
		return
	}
	sec := now.Unix()
	b := &r.buckets[sec%60]
	if b.second != sec {
		*b = bucket{second: sec}
	}
	b.requests++
	if failed {
		b.failures++
	}
	if ms > b.maxMS {
		b.maxMS = ms
	}
}
func (r *Router) expire(now time.Time) {
	if r.current.Version != 0 && !now.Before(r.deadline) {
		r.current = Command{}
		r.buckets = [60]bucket{}
		r.counter = 0
	}
}
func (r *Router) Apply(c Command, until time.Time) error {
	if c.Version < 1 || c.Weight < 0 || c.Weight > 100 || !until.After(time.Now()) {
		return errors.New("invalid or expired traffic command")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if c.Version < r.current.Version || (c.Version == r.current.Version && c.Weight != r.current.Weight) {
		return errors.New("stale traffic command")
	}
	if c != r.current {
		r.counter = 0
		r.buckets = [60]bucket{}
	}
	r.current = c
	r.deadline = until
	return nil
}
func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.expire(time.Now())
	c := r.current
	// An accumulator spaces canary requests evenly across each 100 requests.
	r.counter += c.Weight
	green := r.counter >= 100
	if green {
		r.counter -= 100
	}
	r.mu.Unlock()
	if green {
		r.green.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), sampleKey{}, c.Version)))
		return
	}
	r.blue.ServeHTTP(w, req)
}
func (r *Router) probe(ctx context.Context, up Upstream) bool {
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(up.URL, "/")+up.HealthPath, nil)
	if err != nil {
		return false
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300 && resp.Header.Get("X-NT-Release-Artifact") == up.Artifact
}
func (r *Router) Report(ctx context.Context, instance string, seq int64) Report {
	b := r.probe(ctx, r.origins[0])
	g := r.probe(ctx, r.origins[1])
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.expire(now)
	out := Report{Instance: instance, Sequence: seq, Version: r.current.Version, Weight: r.current.Weight, Blue: b, Green: g}
	for _, v := range r.buckets {
		if now.Unix()-v.second < 60 {
			out.GreenRequests += v.requests
			out.GreenErrors += v.failures
			if v.maxMS > out.MaxLatencyMS {
				out.MaxLatencyMS = v.maxMS
			}
		}
	}
	return out
}
