package projectwindowsjob

import (
	"context"
	"errors"
	"time"

	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectscm"
)

type RuntimeObservation struct {
	State     string    `json:"state"`
	Health    string    `json:"health"`
	Integrity string    `json:"integrity"`
	ProcessID uint32    `json:"processId"`
	CheckedAt time.Time `json:"checkedAt"`
}

func (r RuntimeObservation) validate() error {
	if r.CheckedAt.IsZero() {
		return ErrInvalid
	}
	switch r.State {
	case "absent", "definition_changed":
		if r.ProcessID != 0 || r.Health != "unverified" || r.Integrity != "unverified" {
			return ErrInvalid
		}
	case "running":
		if r.ProcessID == 0 || r.Integrity != "verified" || r.Health != "healthy" && r.Health != "unhealthy" {
			return ErrInvalid
		}
	case "stopped":
		if r.ProcessID != 0 || r.Health != "not_running" || r.Integrity != "verified" {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	return nil
}
func observeRuntime(ctx context.Context, s Scope, q PreparedExecution, jobs storage, d recoveryDriver, guard func(context.Context) error) (Record, error) {
	if guard == nil {
		return Record{}, ErrInvalid
	}
	if e := guard(ctx); e != nil {
		return Record{}, e
	}
	j, e := jobs.load()
	if e != nil {
		return Record{}, e
	}
	r, e := findPreparedExecution(s, q, j)
	if e != nil {
		return Record{}, e
	}
	if len(j.Records) == 0 || j.Records[len(j.Records)-1].RequestSHA256 != r.RequestSHA256 || r.State != projectrunner.Succeeded && r.State != projectrunner.Failed {
		return Record{}, ErrConflict
	}
	v := r.Request.Desired
	if r.Installed != nil {
		v = *r.Installed
	}
	snap, e := d.InspectVersion(ctx, v)
	obs := RuntimeObservation{Health: "unverified", Integrity: "unverified"}
	switch {
	case errors.Is(e, errServiceAbsent):
		obs.State = "absent"
	case errors.Is(e, projectscm.ErrConflict):
		obs.State = "definition_changed"
	case e != nil:
		return Record{}, e
	default:
		if e = d.Verify(ctx, v); e != nil {
			return Record{}, e
		}
		if e = d.Identity(ctx, v); e != nil {
			return Record{}, e
		}
		obs.State = snap.State
		obs.ProcessID = snap.ProcessID
		obs.Integrity = "verified"
		obs.Health = "not_running"
		if snap.State == "running" {
			v.Health.Attempts = 1
			v.Health.Timeout = min(v.Health.Timeout, 3*time.Second)
			e = d.Health(ctx, v)
			if e == nil {
				obs.Health = "healthy"
			} else if errors.Is(e, projectprocess.ErrHealth) {
				obs.Health = "unhealthy"
			} else {
				return Record{}, e
			}
		}
		after, e := d.InspectVersion(ctx, v)
		if e != nil {
			return Record{}, e
		}
		if after != snap {
			return Record{}, ErrConflict
		}
	}
	if e = guard(ctx); e != nil {
		return Record{}, e
	}
	obs.CheckedAt = time.Now().UTC()
	if e = obs.validate(); e != nil {
		return Record{}, e
	}
	r.Runtime = &obs
	return r, nil
}
