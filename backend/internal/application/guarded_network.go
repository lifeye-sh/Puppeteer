package application

import (
	"context"
	"time"
)

// A single bounded network session, interrupted when current authorization is
// revoked. The guard never runs network I/O inside a database transaction.
func (a *App) guardedNetworkLife(ctx context.Context, check func(context.Context) error) (context.Context, func()) {
	return a.guardedNetworkLifeUntil(ctx, check, time.Now().Add(90*time.Second))
}
func (a *App) guardedNetworkLifeUntil(ctx context.Context, check func(context.Context) error, until time.Time) (context.Context, func()) {
	life, cancel := context.WithDeadline(ctx, until)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-life.Done():
				return
			case <-ticker.C:
				c, end := context.WithTimeout(life, time.Second)
				e := check(c)
				end()
				if e != nil {
					cancel()
					return
				}
			}
		}
	}()
	return life, func() { cancel(); <-done }
}
