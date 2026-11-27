package projectwindowsjob

import (
	"context"
	"errors"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectscm"
	"reflect"
	"time"
)

var errServiceAbsent = errors.New("owned Windows service absent")

type ExecutionQuery struct {
	Files         projectrunner.FileRequest `json:"files"`
	RequestSHA256 string                    `json:"requestSha256"`
}

func (q Request) Query() ExecutionQuery { return ExecutionQuery{q.Files, digest(q)} }
func (q ExecutionQuery) Validate(s Scope) error {
	return (PreparationQuery{q.Files, q.RequestSHA256}).Validate(s)
}

// Resolution is a historical observation made under fresh authorization after
// an interrupted lease. It never promotes the original attempt to success.
type Resolution struct {
	At        time.Time `json:"at"`
	State     string    `json:"state"`
	ProcessID uint32    `json:"processId"`
	Health    string    `json:"health"`
}

func (r Record) validateResolution(previousInstalled, previousCurrent *Version) error {
	proof := r.Resolution
	if proof == nil || r.State != projectrunner.Failed || r.Reason != "interrupted_verified" || r.FinishedAt == nil || !r.FinishedAt.Equal(proof.At) || proof.At.Before(r.Request.Files.Deadline) {
		return ErrInvalid
	}
	if r.Installed != nil {
		allowed := false
		for _, v := range []*Version{&r.Request.Desired, previousInstalled, previousCurrent} {
			if v != nil && reflect.DeepEqual(v, r.Installed) {
				allowed = true
			}
		}
		if !allowed {
			return ErrInvalid
		}
	}
	switch proof.State {
	case "absent":
		if proof.ProcessID != 0 || proof.Health != "not_running" || r.Installed != nil || r.Current != nil {
			return ErrInvalid
		}
	case "stopped":
		if proof.ProcessID != 0 || proof.Health != "not_running" || r.Installed == nil || r.Current != nil {
			return ErrInvalid
		}
	case "running":
		if proof.ProcessID == 0 || r.Installed == nil {
			return ErrInvalid
		}
		if proof.Health == "healthy" {
			if !reflect.DeepEqual(r.Current, r.Installed) {
				return ErrInvalid
			}
		} else if proof.Health != "unhealthy" || r.Current != nil {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	return nil
}

type recoveryDriver interface {
	InspectVersion(context.Context, Version) (projectscm.Snapshot, error)
	Verify(context.Context, Version) error
	Identity(context.Context, Version) error
	Health(context.Context, Version) error
}

func recoverExecution(ctx context.Context, s Scope, q ExecutionQuery, store storage, d recoveryDriver, authorize func(context.Context) error) (Record, error) {
	if q.Validate(s) != nil || authorize == nil {
		return Record{}, ErrInvalid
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
		return Record{}, e
	}
	j, e := store.load()
	if e != nil {
		return Record{}, e
	}
	if e = j.validate(s); e != nil {
		return Record{}, e
	}
	if len(j.Records) == 0 {
		return Record{}, ErrConflict
	}
	index := len(j.Records) - 1
	record := j.Records[index]
	if record.RequestSHA256 != q.RequestSHA256 || record.Request.Files != q.Files {
		return Record{}, ErrConflict
	}
	if record.Resolution != nil {
		if e = guard(); e != nil {
			return Record{}, e
		}
		return record, nil
	}
	if record.State != projectrunner.Running && record.State != projectrunner.Unknown {
		return Record{}, ErrConflict
	}
	versions := []Version{record.Request.Desired}
	if index > 0 {
		previous := j.Records[index-1]
		for _, v := range []*Version{previous.Installed, previous.Current} {
			if v != nil {
				versions = append(versions, *v)
			}
		}
	}
	seen := map[string]bool{}
	var installed *Version
	var before projectscm.Snapshot
	absent := false
	for _, version := range versions {
		hash := digest(version)
		if seen[hash] {
			continue
		}
		seen[hash] = true
		if e = guard(); e != nil {
			return Record{}, e
		}
		before, e = d.InspectVersion(ctx, version)
		if errors.Is(e, errServiceAbsent) {
			absent = true
			break
		}
		if errors.Is(e, projectscm.ErrConflict) {
			continue
		}
		if e != nil {
			return Record{}, e
		}
		candidate := version
		installed = &candidate
		break
	}
	proof := Resolution{Health: "not_running"}
	var current *Version
	if absent {
		if _, e = d.InspectVersion(ctx, record.Request.Desired); !errors.Is(e, errServiceAbsent) {
			if e == nil {
				e = ErrConflict
			}
			return Record{}, e
		}
		proof.State = "absent"
	} else {
		if installed == nil {
			return Record{}, ErrConflict
		}
		if before.State != "running" && before.State != "stopped" || before.State == "running" && before.ProcessID == 0 || before.State == "stopped" && before.ProcessID != 0 {
			return Record{}, ErrConflict
		}
		if e = d.Verify(ctx, *installed); e != nil {
			return Record{}, e
		}
		if e = d.Identity(ctx, *installed); e != nil {
			return Record{}, e
		}
		proof.State = before.State
		proof.ProcessID = before.ProcessID
		if before.State == "running" {
			e = d.Health(ctx, *installed)
			if e == nil {
				proof.Health = "healthy"
				current = installed
			} else if errors.Is(e, projectprocess.ErrHealth) {
				proof.Health = "unhealthy"
			} else {
				return Record{}, e
			}
		}
		after, inspectErr := d.InspectVersion(ctx, *installed)
		if inspectErr != nil {
			return Record{}, inspectErr
		}
		if after != before {
			return Record{}, ErrConflict
		}
	}
	if e = guard(); e != nil {
		return Record{}, e
	}
	proof.At = time.Now().UTC()
	record.State = projectrunner.Failed
	record.Reason = "interrupted_verified"
	record.FinishedAt = &proof.At
	record.Resolution = &proof
	record.Installed = installed
	record.Current = current
	j.Records[index] = record
	if e = j.validate(s); e != nil {
		return Record{}, e
	}
	if e = store.save(j); e != nil {
		return Record{}, errors.Join(ErrUnknown, e)
	}
	if e = guard(); e != nil {
		return Record{}, errors.Join(ErrUnknown, e)
	}
	return record, nil
}
