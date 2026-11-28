// nt-release-traffic runs one operator-bound blue/green HTTP listener.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"time"

	"puppeteer/backend/internal/platform/projecttraffic"
)

type config struct {
	ControlURL string                  `json:"controlUrl"`
	Listen     string                  `json:"listen"`
	RouteID    string                  `json:"routeId"`
	Snapshot   string                  `json:"snapshotSha256"`
	BlueAsset  string                  `json:"blueAssetId"`
	GreenAsset string                  `json:"greenAssetId"`
	Blue       projecttraffic.Upstream `json:"blue"`
	Green      projecttraffic.Upstream `json:"green"`
}

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: nt-release-traffic CONFIG.json")
	}
	raw, err := os.ReadFile(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	var c config
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err = d.Decode(&c); err != nil {
		log.Fatal(err)
	}
	token := os.Getenv("NT_TRAFFIC_TOKEN")
	if len(token) < 32 || !projecttraffic.ValidID(c.RouteID) || !projecttraffic.ValidID(c.BlueAsset) || !projecttraffic.ValidID(c.GreenAsset) || c.BlueAsset == c.GreenAsset || len(c.Snapshot) != 64 || c.Listen == "" {
		log.Fatal("invalid traffic router identity or credential")
	}
	u, err := url.Parse(c.ControlURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback())) {
		log.Fatal("control URL requires HTTPS or loopback HTTP")
	}
	router, err := projecttraffic.NewRouter(c.Blue, c.Green)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	server := &http.Server{Addr: c.Listen, Handler: router, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second}
	listener, err := net.Listen("tcp", c.Listen)
	if err != nil {
		log.Fatal(err)
	}
	go func() {
		<-ctx.Done()
		timeout, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		server.Shutdown(timeout)
	}()
	go syncRouter(ctx, c, token, router)
	if err = server.Serve(listener); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
func syncRouter(ctx context.Context, c config, token string, router *projecttraffic.Router) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		log.Fatal(err)
	}
	instance := fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
	client := &http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	endpoint := strings.TrimRight(c.ControlURL, "/") + "/api/release-traffic/" + c.RouteID + "/sync"
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for seq := int64(1); ; seq++ {
		report := router.Report(ctx, instance, seq)
		raw, _ := json.Marshal(map[string]any{"report": report, "blueAssetId": c.BlueAsset, "greenAssetId": c.GreenAsset, "snapshotSha256": c.Snapshot, "blueArtifact": c.Blue.Artifact, "greenArtifact": c.Green.Artifact})
		req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(raw))
		if err != nil {
			log.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Origin", strings.TrimRight(c.ControlURL, "/"))
		until := time.Now().Add(projecttraffic.Lease)
		resp, err := client.Do(req)
		if err == nil {
			var cmd projecttraffic.Command
			if resp.StatusCode == 200 && json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&cmd) == nil {
				err = router.Apply(cmd, until)
			} else {
				err = fmt.Errorf("control returned %d", resp.StatusCode)
			}
			resp.Body.Close()
		}
		if err != nil && ctx.Err() == nil {
			log.Printf("traffic sync: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
