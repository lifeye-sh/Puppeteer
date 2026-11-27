package projectcompose

import (
	"context"
	"puppeteer/backend/internal/platform/projectprocess"
	"sort"
	"strings"
	"time"
)

// Process stamps are kept in the local journal. A previously running process
// alone is insufficient evidence that an interrupted restart took effect.
type ProcessStamp struct {
	Container string    `json:"container"`
	StartedAt time.Time `json:"startedAt"`
}

func (c Client) OperationEvidence(ctx context.Context, id Identity, arch string, cfg Config) ([]ProcessStamp, bool, error) {
	st, e := c.Inspect(ctx, id, arch, cfg)
	if e != nil {
		return nil, false, e
	}
	if len(st.Containers) != len(cfg.Services) {
		return nil, false, ErrConflict
	}
	stopped := true
	stamps := make([]ProcessStamp, 0, len(st.Containers))
	for _, v := range st.Containers {
		if !validContainerID(v.ID) || v.State.StartedAt.IsZero() {
			return nil, false, ErrConflict
		}
		if v.State.Running || v.State.Status != "exited" {
			stopped = false
		}
		stamps = append(stamps, ProcessStamp{v.ID, v.State.StartedAt.UTC()})
	}
	sort.Slice(stamps, func(i, j int) bool { return stamps[i].Container < stamps[j].Container })
	return stamps, stopped, nil
}
func validContainerID(id string) bool {
	return len(id) == 64 && strings.Trim(id, "0123456789abcdef") == ""
}
func ValidProcessStamps(stamps []ProcessStamp) bool {
	if len(stamps) > 16 {
		return false
	}
	for i, v := range stamps {
		if !validContainerID(v.Container) || v.StartedAt.IsZero() || i > 0 && stamps[i-1].Container >= v.Container {
			return false
		}
	}
	return true
}
func (c Client) Operate(ctx context.Context, id Identity, arch string, cfg Config, action string) error {
	if _, _, e := c.OperationEvidence(ctx, id, arch, cfg); e != nil {
		return e
	}
	d, e := Render(id, arch, cfg)
	if e != nil {
		return e
	}
	var args []string
	switch action {
	case "start":
		args = []string{"start"}
	case "stop", "restart":
		args = []string{action, "--timeout", "30"}
	default:
		return ErrInvalid
	}
	_, e = c.compose(ctx, d, args...)
	return e
}
func (c Client) VerifyOperation(ctx context.Context, id Identity, arch string, cfg Config, health projectprocess.Health, action string, before []ProcessStamp) error {
	after, stopped, e := c.OperationEvidence(ctx, id, arch, cfg)
	if e != nil {
		return e
	}
	if len(before) != len(after) {
		return ErrConflict
	}
	for i := range after {
		if before[i].Container != after[i].Container || action == "restart" && !after[i].StartedAt.After(before[i].StartedAt) {
			return ErrUncertain
		}
	}
	if action == "stop" {
		if !stopped {
			return ErrUncertain
		}
		return nil
	}
	if action != "start" && action != "restart" {
		return ErrInvalid
	}
	return c.VerifyReady(ctx, id, arch, cfg, health)
}
