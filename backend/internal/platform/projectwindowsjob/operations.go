package projectwindowsjob

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

const OperationStream = "project-windows.operation.v1"
const OperationResolveStream = "project-windows.operation.resolve.v1"

type Operation struct {
	ID         string    `json:"id"`
	ActorID    string    `json:"actorId"`
	Action     string    `json:"action"`
	LeaseEpoch int64     `json:"leaseEpoch"`
	IssuedAt   time.Time `json:"issuedAt"`
	Deadline   time.Time `json:"deadline"`
}

func (o Operation) valid() bool {
	for _, str := range []string{o.ID, o.ActorID} {
		id, e := uuid.Parse(str)
		if e != nil || id == uuid.Nil || id.String() != str {
			return false
		}
	}
	return (o.Action == "stop" || o.Action == "start" || o.Action == "restart") && o.LeaseEpoch > 0 && !o.IssuedAt.IsZero() && o.Deadline.After(o.IssuedAt) && o.Deadline.Sub(o.IssuedAt) <= 2*time.Minute
}

type OperationResult struct {
	Operation   Operation           `json:"operation"`
	SourceID    string              `json:"sourceId"`
	State       string              `json:"state"`
	Reason      string              `json:"reason,omitempty"`
	Observation *RuntimeObservation `json:"observation,omitempty"`
}

func (r OperationResult) validate() error {
	if !r.Operation.valid() {
		return ErrInvalid
	}
	switch r.State {
	case "unknown":
		if r.Reason != "" || r.Observation != nil {
			return ErrInvalid
		}
	case "succeeded", "failed":
		if r.Observation == nil || r.Observation.validate() != nil || r.Observation.Integrity != "verified" || r.Observation.CheckedAt.Before(r.Operation.IssuedAt) {
			return ErrInvalid
		}
		reached := r.Operation.Action == "stop" && r.Observation.State == "stopped" || r.Operation.Action != "stop" && r.Observation.State == "running" && r.Observation.Health == "healthy"
		if r.State == "succeeded" {
			if !reached || r.Reason != "" || !r.Observation.CheckedAt.Before(r.Operation.Deadline) {
				return ErrInvalid
			}
		} else {
			switch r.Reason {
			case "health_failed":
				if r.Observation.Health != "unhealthy" || !r.Observation.CheckedAt.Before(r.Operation.Deadline) {
					return ErrInvalid
				}
			case "interrupted_verified", "not_started":
				if r.Observation.CheckedAt.Before(r.Operation.Deadline) {
					return ErrInvalid
				}
			default:
				return ErrInvalid
			}
		}
	default:
		return ErrInvalid
	}
	return nil
}
func (j View) validateOperations() error {
	if len(j.Operations) > maxRecords {
		return ErrInvalid
	}
	sources := map[string]Record{}
	for _, r := range j.Records {
		sources[r.Request.Files.Binding.RunID] = r
	}
	seen := map[string]bool{}
	var epoch int64
	for i, r := range j.Operations {
		source, ok := sources[r.SourceID]
		if !ok || source.Current == nil || source.Request.Files.Binding.LeaseEpoch >= r.Operation.LeaseEpoch || seen[r.Operation.ID] || r.Operation.LeaseEpoch <= epoch || r.validate() != nil {
			return ErrInvalid
		}
		if r.State == "unknown" && (i != len(j.Operations)-1 || j.Records[len(j.Records)-1].RequestSHA256 != source.RequestSHA256) {
			return ErrConflict
		}
		seen[r.Operation.ID] = true
		epoch = r.Operation.LeaseEpoch
	}
	return nil
}
func (j View) operationAllowsLease(epoch int64) bool {
	if len(j.Operations) == 0 {
		return true
	}
	last := j.Operations[len(j.Operations)-1]
	return last.State != "unknown" && epoch > last.Operation.LeaseEpoch
}

type operationDriver interface {
	recoveryDriver
	Start(context.Context, Version) error
	Stop(context.Context, Version) error
}

func operate(ctx context.Context, s Scope, m ExecutionMessage, jobs storage, d operationDriver, guard func(context.Context) error) (Record, error) {
	if guard == nil || m.Operation == nil || m.Request.Validate(s) != nil {
		return Record{}, ErrInvalid
	}
	check := func(c context.Context) error {
		if e := m.Fresh(time.Now().UTC()); e != nil {
			return e
		}
		if e := c.Err(); e != nil {
			return e
		}
		return guard(c)
	}
	if e := check(ctx); e != nil {
		return Record{}, e
	}
	j, e := jobs.load()
	if e != nil {
		return Record{}, e
	}
	r, e := findPreparedExecution(s, m.Request, j)
	if e != nil {
		return Record{}, e
	}
	if r.Current == nil || r.Installed == nil || j.Records[len(j.Records)-1].RequestSHA256 != r.RequestSHA256 || (r.State != projectrunner.Succeeded && r.State != projectrunner.Failed) {
		return Record{}, ErrConflict
	}
	version := *r.Current
	o := *m.Operation
	idx := len(j.Operations)
	result := OperationResult{Operation: o, SourceID: r.Request.Files.Binding.RunID, State: "unknown"}
	missing := true
	for i, old := range j.Operations {
		if old.Operation.ID != o.ID {
			continue
		}
		if old.Operation != o || old.SourceID != result.SourceID {
			return Record{}, ErrConflict
		}
		idx = i
		result = old
		missing = false
		break
	}
	if !missing {
		if result.State != "unknown" {
			r.Operation = &result
			return r, nil
		}
		if m.Type != OperationResolveStream {
			return Record{}, ErrUnknown
		}
	} else if idx >= maxRecords || o.LeaseEpoch <= j.Epoch || !j.operationAllowsLease(o.LeaseEpoch) {
		return Record{}, ErrConflict
	}
	// Check the service definition, file integrity and service SID before both actions and reconciliation.
	before, e := observeRuntime(ctx, s, m.Request, jobs, d, check)
	if e != nil {
		return Record{}, e
	}
	if before.Runtime.Integrity != "verified" {
		return Record{}, ErrConflict
	}
	if m.Type == OperationResolveStream {
		result.State = "failed"
		result.Reason = "interrupted_verified"
		if missing {
			result.Reason = "not_started"
		}
		result.Observation = before.Runtime
	} else {
		if !missing {
			return Record{}, ErrUnknown
		}
		j.Operations = append(j.Operations, result)
		if e = jobs.save(j); e != nil {
			return Record{}, e
		}
		if e = check(ctx); e != nil {
			return Record{}, e
		}
		if o.Action != "start" {
			if e = d.Stop(ctx, version); e != nil {
				return Record{}, errors.Join(ErrUnknown, e)
			}
		}
		if o.Action != "stop" {
			if e = check(ctx); e != nil {
				return Record{}, e
			}
			if e = d.Start(ctx, version); e != nil {
				return Record{}, errors.Join(ErrUnknown, e)
			}
			// Allow the whole deployment-defined health retry window after SCM reports Running.
			if e = d.Health(ctx, version); e != nil && !errors.Is(e, projectprocess.ErrHealth) {
				return Record{}, errors.Join(ErrUnknown, e)
			}
		}
		after, e := observeRuntime(ctx, s, m.Request, jobs, d, check)
		if e != nil {
			return Record{}, e
		}
		result.Observation = after.Runtime
		result.State = "succeeded"
		if o.Action != "stop" && after.Runtime.Health == "unhealthy" {
			result.State = "failed"
			result.Reason = "health_failed"
		}
	}
	if e = result.validate(); e != nil {
		return Record{}, e
	}
	if e = check(ctx); e != nil {
		return Record{}, e
	}
	if idx == len(j.Operations) {
		j.Operations = append(j.Operations, result)
	} else {
		j.Operations[idx] = result
	}
	if e = jobs.save(j); e != nil {
		return Record{}, e
	}
	r.Operation = &result
	return r, nil
}
