package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

// SaveConfig publishes a flushed replacement using the platform private-file rules.
func SaveConfig(path string, c Config) error {
	raw, e := json.MarshalIndent(c, "", "  ")
	if e != nil {
		return e
	}
	if len(raw) > 16*1024 {
		return errors.New("config exceeds 16 KiB")
	}
	return saveConfigFile(path, raw)
}

func Rotate(ctx context.Context, path string, c *Config) error {
	client, e := c.Client()
	if e != nil {
		return e
	}
	defer client.CloseIdleConnections()
	if c.PendingKey == "" {
		var b [32]byte
		if _, e := rand.Read(b[:]); e != nil {
			return e
		}
		next := *c
		next.PendingKey = hex.EncodeToString(b[:])
		if e := SaveConfig(path, next); e != nil {
			return e
		}
		*c = next
	}
	ctx, done := context.WithTimeout(ctx, 15*time.Second)
	defer done()
	raw, _ := json.Marshal(map[string]string{"nextKey": c.PendingKey})
	req, e := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(c.Endpoint, "/")+"/api/agent/v1/rotate", bytes.NewReader(raw))
	if e != nil {
		return e
	}
	DeviceAuth(req.Header, *c)
	req.Header.Set("Content-Type", "application/json")
	res, e := client.Do(req)
	if e != nil {
		return errors.New("rotation unavailable; pending key retained")
	}
	defer res.Body.Close()
	if res.StatusCode != 204 {
		return errors.New("rotation rejected; pending key retained")
	}
	next := *c
	next.DeviceKey = c.PendingKey
	next.PendingKey = ""
	if e = SaveConfig(path, next); e != nil {
		return e
	}
	*c = next
	return nil
}
