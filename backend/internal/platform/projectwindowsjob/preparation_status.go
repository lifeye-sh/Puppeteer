package projectwindowsjob

import (
	"context"
	"errors"
	"os"
	"puppeteer/backend/internal/platform/projectrunner"
	"reflect"
	"time"
)

// PreparationQuery refers to the complete immutable original request. The
// caller must provide fresh authorization, independently of that expired lease.
type PreparationQuery struct {
	Files         projectrunner.FileRequest `json:"files"`
	RequestSHA256 string                    `json:"requestSha256"`
}

func (q PrepareRequest) Query() PreparationQuery { return PreparationQuery{q.Files, digest(q)} }
func (q PreparationQuery) Validate(s Scope) error {
	if !serviceFiles(q.Files) {
		return ErrInvalid
	}
	f := q.Files
	if s.Validate() != nil || f.Validate() != nil || f.Platform.OS != "windows" || f.Binding.ProjectID != s.Owner.ProjectID || f.UnitID != s.Owner.UnitID || f.Binding.TargetID != s.Owner.TargetID || f.Binding.RunnerID != s.Owner.RunnerID || !hashOK(q.RequestSHA256) {
		return ErrInvalid
	}
	return nil
}

// PreparationStatus intentionally omits local paths, SID, configuration content
// and service command lines. Ready describes preparation, not application health.
type PreparationStatus struct {
	RequestID      string              `json:"requestId"`
	RequestSHA256  string              `json:"requestSha256"`
	State          string              `json:"state"`
	Phase          string              `json:"phase"`
	StartedAt      time.Time           `json:"startedAt"`
	FinishedAt     *time.Time          `json:"finishedAt,omitempty"`
	AbandonedAt    *time.Time          `json:"abandonedAt,omitempty"`
	ExecutionState projectrunner.State `json:"executionState,omitempty"`
	ConfigSHA256   string              `json:"configSha256,omitempty"`
	ManifestSHA256 string              `json:"manifestSha256,omitempty"`
}

func preparationStatus(p Preparation, j View) PreparationStatus {
	state := p.State
	if state == "preparing" {
		state = "unknown"
	}
	out := PreparationStatus{RequestID: p.Files.Binding.RequestID, RequestSHA256: p.RequestSHA256, State: state, Phase: p.Phase, StartedAt: p.StartedAt, FinishedAt: p.FinishedAt, AbandonedAt: p.AbandonedAt}
	if p.Desired != nil {
		out.ConfigSHA256 = p.Desired.ConfigSHA256
		out.ManifestSHA256 = p.Desired.Publication.ManifestSHA256
	}
	for _, r := range j.Records {
		if r.Request.Files.Binding.RequestID == p.Files.Binding.RequestID {
			out.ExecutionState = r.State
			if out.ExecutionState == projectrunner.Running {
				out.ExecutionState = projectrunner.Unknown
			}
			break
		}
	}
	return out
}

func inspectPreparation(ctx context.Context, s Scope, q PreparationQuery, jobs storage, store preparationStore, authorize func(context.Context) error) (PreparationStatus, error) {
	if q.Validate(s) != nil || authorize == nil {
		return PreparationStatus{}, ErrInvalid
	}
	guard := func() error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if e := authorize(ctx); e != nil {
			return e
		}
		return ctx.Err()
	}
	if e := guard(); e != nil {
		return PreparationStatus{}, e
	}
	p, e := store.loadPreparation()
	if e != nil {
		return PreparationStatus{}, e
	}
	if e = p.validate(s); e != nil {
		return PreparationStatus{}, e
	}
	if p.Files != q.Files || p.RequestSHA256 != q.RequestSHA256 {
		return PreparationStatus{}, ErrConflict
	}
	j, e := jobs.load()
	if e != nil {
		return PreparationStatus{}, e
	}
	if e = j.validate(s); e != nil {
		return PreparationStatus{}, e
	}
	for _, record := range j.Records {
		if record.Request.Files.Binding.RequestID == p.Files.Binding.RequestID {
			if p.State != "ready" || p.Desired == nil || record.Request.Files != p.Files || !reflect.DeepEqual(record.Request.Desired, *p.Desired) {
				return PreparationStatus{}, ErrConflict
			}
		}
	}
	if e = guard(); e != nil {
		return PreparationStatus{}, e
	}
	return preparationStatus(p, j), nil
}

// abandonPreparation changes only a preparation's durable status. All native
// deployment drivers are deliberately absent from this recovery path.
func abandonPreparation(ctx context.Context, s Scope, q PreparationQuery, jobs storage, store preparationStore, authorize func(context.Context) error) (PreparationStatus, error) {
	if q.Validate(s) != nil || authorize == nil {
		return PreparationStatus{}, ErrInvalid
	}
	guard := func() error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if time.Now().UTC().Before(q.Files.Deadline) {
			return ErrConflict
		}
		if e := authorize(ctx); e != nil {
			return e
		}
		return ctx.Err()
	}
	if e := guard(); e != nil {
		return PreparationStatus{}, e
	}
	p, e := store.loadPreparation()
	missing := errors.Is(e, os.ErrNotExist)
	if e != nil && !missing {
		return PreparationStatus{}, e
	}
	if !missing && p.validate(s) != nil {
		return PreparationStatus{}, ErrInvalid
	}
	j, e := jobs.load()
	if e != nil {
		return PreparationStatus{}, e
	}
	if e = j.validate(s); e != nil {
		return PreparationStatus{}, e
	}
	if !missing && p.Files.Binding.RequestID == q.Files.Binding.RequestID {
		// A completed runtime package must be verified for recovery. A failed
		// integrity or ACL check cannot be converted to a cancellation.
		if s.EnvironmentOnly() && p.State == "ready" {
			return PreparationStatus{}, ErrConflict
		}
		if p.Files != q.Files || p.RequestSHA256 != q.RequestSHA256 {
			return PreparationStatus{}, ErrConflict
		}
	} else {
		// The slot may still describe the previous completed attempt. Apply the
		// same fencing rules as preparation admission before replacing it.
		if !missing {
			if p.Files.Binding.LeaseEpoch >= q.Files.Binding.LeaseEpoch {
				return PreparationStatus{}, ErrConflict
			}
			if p.State == "abandoned" || s.EnvironmentOnly() && p.State == "ready" {
				if p.Files.ExpectedRevision != int64(len(j.Records)) {
					return PreparationStatus{}, ErrConflict
				}
			} else {
				if p.State != "ready" || p.Desired == nil || len(j.Records) == 0 {
					return PreparationStatus{}, ErrUnknown
				}
				last := j.Records[len(j.Records)-1]
				if last.Request.Files != p.Files || !reflect.DeepEqual(last.Request.Desired, *p.Desired) || last.State != projectrunner.Succeeded && last.State != projectrunner.Failed {
					return PreparationStatus{}, ErrUnknown
				}
			}
		}
		// Only commit this after proving the execution journal did not admit it.
		p = Preparation{Version: 1, Scope: s, Files: q.Files, RequestSHA256: q.RequestSHA256, Phase: "not_received"}
	}
	// A matching revision plus lower execution epoch proves Execute never admitted
	// this attempt. Keep all requests blocked once service mutation may have begun.
	if int64(len(j.Records)) != q.Files.ExpectedRevision || j.Epoch >= q.Files.Binding.LeaseEpoch {
		return PreparationStatus{}, ErrConflict
	}
	if len(j.Records) > 0 {
		state := j.Records[len(j.Records)-1].State
		if state != projectrunner.Succeeded && state != projectrunner.Failed {
			return PreparationStatus{}, ErrUnknown
		}
	}
	for _, r := range j.Records {
		if r.Request.Files.Binding.RequestID == q.Files.Binding.RequestID {
			return PreparationStatus{}, ErrConflict
		}
	}
	if e = guard(); e != nil {
		return PreparationStatus{}, e
	}
	if p.State == "abandoned" {
		return preparationStatus(p, j), nil
	}
	now := time.Now().UTC()
	p.State = "abandoned"
	p.AbandonedAt = &now
	if e = p.validate(s); e != nil {
		return PreparationStatus{}, e
	}
	if e = store.savePreparation(p); e != nil {
		return PreparationStatus{}, errors.Join(ErrUnknown, e)
	}
	if e = guard(); e != nil {
		return PreparationStatus{}, errors.Join(ErrUnknown, e)
	}
	return preparationStatus(p, j), nil
}
