package projecttraffic

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTrafficRouterActualSplitProbeMetricsAndLease(t *testing.T) {
	sha := strings.Repeat("a", 64)
	var reject atomic.Bool
	upstream := func(name string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/ready" {
				if !reject.Load() || name == "blue" {
					w.Header().Set("X-NT-Release-Artifact", sha)
				}
				return
			}
			if name == "green" && reject.Load() {
				w.WriteHeader(500)
			}
			io.WriteString(w, name)
		}))
	}
	blue := upstream("blue")
	defer blue.Close()
	green := upstream("green")
	defer green.Close()
	router, e := NewRouter(Upstream{blue.URL, "/ready", sha}, Upstream{green.URL, "/ready", sha})
	if e != nil {
		t.Fatal(e)
	}
	edge := httptest.NewServer(router)
	defer edge.Close()
	const id = "622148d0-75f7-4e57-8901-5242b528df30"
	apply := func(v int64, p int) {
		t.Helper()
		if e := router.Apply(Command{v, p}, time.Now().Add(Lease)); e != nil {
			t.Fatal(e)
		}
	}
	sample := func(n int) int {
		t.Helper()
		count := 0
		for range n {
			res, e := edge.Client().Get(edge.URL + "/application")
			if e != nil {
				t.Fatal(e)
			}
			b, e := io.ReadAll(res.Body)
			res.Body.Close()
			if e != nil {
				t.Fatal(e)
			}
			if string(b) == "green" {
				count++
			} else if string(b) != "blue" {
				t.Fatalf("wrong upstream: %s", b)
			}
		}
		return count
	}
	if sample(5) != 0 {
		t.Fatal("initial route")
	}
	apply(1, 25)
	if sample(100) != 25 {
		t.Fatal("canary did not route 25 percent")
	}
	r := router.Report(context.Background(), id, 1)
	p := Policy{10, 5, 1000, 5}
	if !p.Gate(r, 10*time.Second) || r.GreenRequests != 25 || p.Gate(r, time.Second) {
		t.Fatal(r)
	}
	reject.Store(true)
	sample(12)
	r = router.Report(context.Background(), id, 2)
	if r.Green || !r.Blue || r.GreenErrors != 3 || p.Gate(r, 10*time.Second) {
		t.Fatal(r)
	}
	r.Green = true
	if p.Failure(r) != "error_rate" {
		t.Fatal(r)
	}
	r.GreenErrors = 0
	r.MaxLatencyMS = 1001
	if p.Failure(r) != "latency" {
		t.Fatal(r)
	}
	apply(2, 100)
	if sample(5) != 5 {
		t.Fatal("blue/green cutover")
	}
	if e := router.Apply(Command{1, 25}, time.Now().Add(Lease)); e == nil {
		t.Fatal("accepted stale command")
	}
	router.mu.Lock()
	router.deadline = time.Now().Add(-time.Second)
	router.mu.Unlock()
	if sample(5) != 0 {
		t.Fatal("lost controller lease did not return blue")
	}
}
