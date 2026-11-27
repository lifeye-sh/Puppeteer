package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"puppeteer/backend/internal/agent"
	"strings"
	"testing"
	"time"
)

func TestWorkerCancellation(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		name := "reconnect"
		if blocked {
			name = "handshake"
		}
		t.Run(name, func(t *testing.T) {
			entered := make(chan struct{}, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				select {
				case entered <- struct{}{}:
				default:
				}
				if blocked {
					select {
					case <-r.Context().Done():
					case <-time.After(5 * time.Second):
					}
					return
				}
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer srv.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- runAgent(ctx, agent.Config{Endpoint: srv.URL, DeviceKey: strings.Repeat("a", 64), AllowInsecureDevelopment: true}, "", "")
			}()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("worker did not connect")
			}
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("worker ignored cancellation")
			}
		})
	}
}
