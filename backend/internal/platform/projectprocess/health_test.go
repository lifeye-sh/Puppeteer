package projectprocess

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func digest(value string) string { s := sha256.Sum256([]byte(value)); return hex.EncodeToString(s[:]) }
func healthFor(port int, body string) Health {
	return Health{Kind: "http", Port: port, Path: "/health", ExpectedStatus: 200, BodySHA256: digest(body), Timeout: 100 * time.Millisecond, Interval: 10 * time.Millisecond, Attempts: 30}
}
func serverPort(t *testing.T, addr string) int {
	t.Helper()
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(p)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestHealthStatusBodyBoundsRedirectAndTLS(t *testing.T) {
	var redirected atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.Write([]byte("v1"))
		case "/redirect":
			http.Redirect(w, r, "/destination", 302)
		case "/destination":
			redirected.Add(1)
			w.Write([]byte("v1"))
		case "/large":
			w.Write([]byte(strings.Repeat("x", maxHealthBody+1)))
		case "/slow":
			select {
			case <-r.Context().Done():
			case <-time.After(time.Second):
			}
		default:
			w.WriteHeader(503)
		}
	}))
	defer server.Close()
	h := healthFor(serverPort(t, server.Listener.Addr().String()), "v1")
	h.Attempts = 1
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	if err := WaitHealthy(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/redirect", "/large", "/slow", "/unhealthy"} {
		bad := h
		bad.Path = path
		if err := WaitHealthy(context.Background(), bad); !errors.Is(err, ErrHealth) {
			t.Fatal(path, err)
		}
	}
	if redirected.Load() != 0 {
		t.Fatal("followed redirect")
	}
	bad := h
	bad.BodySHA256 = digest("v2")
	if err := WaitHealthy(context.Background(), bad); !errors.Is(err, ErrHealth) {
		t.Fatal(err)
	}
	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("v1")) }))
	defer tlsServer.Close()
	bad = h
	bad.TLS = true
	bad.Port = serverPort(t, tlsServer.Listener.Addr().String())
	if err := WaitHealthy(context.Background(), bad); !errors.Is(err, ErrHealth) {
		t.Fatal("untrusted TLS certificate accepted", err)
	}
}

func TestHealthTCPRetryCancellationAndInvalid(t *testing.T) {
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if count.Add(1) < 3 {
			w.WriteHeader(503)
			return
		}
		w.Write([]byte("v1"))
	}))
	defer server.Close()
	h := healthFor(serverPort(t, server.Listener.Addr().String()), "v1")
	if err := WaitHealthy(context.Background(), h); err != nil || count.Load() != 3 {
		t.Fatal(err, count.Load())
	}
	tcp := Health{Kind: "tcp", Port: h.Port, Timeout: time.Second, Interval: time.Millisecond, Attempts: 1}
	if err := WaitHealthy(context.Background(), tcp); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := WaitHealthy(ctx, h); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, path := range []string{"//example.com/", "http://example.com/", "/a?secret=x", "/a#fragment", "/%0a", "/a\\b"} {
		bad := h
		bad.Path = path
		if err := WaitHealthy(context.Background(), bad); !errors.Is(err, ErrInvalid) {
			t.Fatal(path, err)
		}
	}
}
