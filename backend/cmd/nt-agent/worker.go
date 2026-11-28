package main

import (
	"context"
	"errors"
	"log"
	"math/rand/v2"
	"puppeteer/backend/internal/agent"
	"puppeteer/backend/internal/agentupdate"
	"time"
)

// runAgent is shared by the foreground runner and the future Windows service.
// Cancellation waits for RunConnection cleanup before returning.
func runAgent(ctx context.Context, c agent.Config, configPath, healthFile string) error {
	c.Managed = healthFile != ""
	c.Version = version
	backoff := time.Second
	for ctx.Err() == nil {
		if c.PendingKey != "" {
			if e := agent.Rotate(ctx, configPath, &c); e != nil {
				log.Print("rotation pending; retrying without exposing credentials")
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(5 * time.Second):
				}
				continue
			}
		}
		started := time.Now()
		e := agent.RunConnection(ctx, c, func(epoch int64) {
			if healthFile != "" {
				_ = agentupdate.WriteJSON(healthFile, map[string]int64{"epoch": epoch})
			}
			log.Printf("control channel online, epoch %d (scoped SSH dialing enabled)", epoch)
		})
		if errors.Is(e, agent.ErrUpdate) {
			return nil
		}
		if errors.Is(e, agent.ErrRotate) {
			if e = agent.Rotate(ctx, configPath, &c); e != nil {
				log.Print("rotation pending; retrying")
			}
			continue
		}
		if ctx.Err() != nil {
			break
		}
		if time.Since(started) > time.Minute {
			backoff = time.Second
		}
		log.Printf("control channel disconnected: %v; retrying", e)
		timer := time.NewTimer(backoff + time.Duration(rand.Int64N(int64(backoff/2)+1)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
		backoff *= 2
		if backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
	}
	return nil
}
