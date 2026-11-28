//go:build linux

package projectfilejob

import (
	"context"
	"errors"
	"os"
	"puppeteer/backend/internal/platform/projectcompose"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

// Select the verified active deployment under the same lock used for releases.
// After compensation the current selector records the attempted candidate, but
// the running containers belong to the last successful configuration.
func composeOperationSource(ctx context.Context, root *os.Root, o Owner, j journal, q projectrunner.FileRequest) (Record, *projectcompose.Config, projectrunner.FileRequest, error) {
	var r Record
	digest, e := q.Digest()
	if e != nil || !o.matches(q) || q.Compose == nil || len(j.Records) == 0 {
		return r, nil, q, ErrScope
	}
	r = j.Records[len(j.Records)-1]
	if r.RequestSHA256 != digest || !r.terminal() || r.Candidate == nil {
		return r, nil, q, ErrConflict
	}
	files, e := root.OpenRoot("files")
	if e != nil {
		return r, nil, q, e
	}
	defer files.Close()
	v, e := projectfiles.InspectRelease(ctx, files, o.releaseOwner())
	if e != nil {
		return r, nil, q, e
	}
	if v.PendingRequestID != "" || v.Revision != q.ExpectedRevision+1 || v.Current == nil || *v.Current != *r.Candidate {
		return r, nil, q, ErrConflict
	}
	if e = checkCurrent(root, v.Current); e != nil {
		return r, nil, q, e
	}
	if _, e = projectfiles.Verify(ctx, files, *r.Candidate); e != nil {
		return r, nil, q, e
	}
	id := projectcompose.Identity{ProjectID: o.ProjectID, UnitID: o.UnitID}
	cfg, e := readCurrentCompose(root, id, q)
	if e != nil {
		return r, nil, q, e
	}
	if r.Recovery != "health_failed_rolled_back" {
		return r, cfg, q, nil
	}
	for i := len(j.Records) - 2; i >= 0; i-- {
		prev := j.Records[i]
		if prev.State != projectrunner.Succeeded {
			continue
		}
		if prev.Candidate == nil || prev.Retirement != "" || prev.Request.ArtifactSHA256 != r.CurrentArtifactSHA256 {
			return r, nil, q, ErrConflict
		}
		if _, e = projectfiles.Verify(ctx, files, *prev.Candidate); e != nil {
			return r, nil, q, e
		}
		cfg, actual, e := lastHealthyCompose(root, id, j.Records[:i+1])
		return r, cfg, actual, e
	}
	return r, nil, q, ErrConflict
}

func InspectComposeRuntime(ctx context.Context, root *os.Root, o Owner, q projectrunner.FileRequest, client *projectcompose.Client) (projectrunner.FileReceipt, string, error) {
	var result projectrunner.FileReceipt
	if client == nil {
		return result, "", ErrScope
	}
	dir, e := lock(ctx, root)
	if e != nil {
		return result, "", e
	}
	defer dir.Close()
	j, e := read(root, o)
	if e != nil {
		return result, "", e
	}
	r, cfg, actual, e := composeOperationSource(ctx, root, o, j, q)
	if e != nil {
		return result, "", e
	}
	id := projectcompose.Identity{ProjectID: o.ProjectID, UnitID: o.UnitID}
	state := "healthy"
	if r.Recovery == "health_failed_removed" {
		state = "removed"
		e = client.VerifyAbsent(ctx, id, q.Platform.Architecture, *cfg)
	} else {
		// A stopped application has all owned containers intact and exited.
		status, err := client.Inspect(ctx, id, q.Platform.Architecture, *cfg)
		if err != nil {
			return result, "", err
		}
		if len(status.Containers) != len(cfg.Services) {
			return result, "", ErrConflict
		}
		stopped, cleanExit := true, true
		for _, v := range status.Containers {
			if v.State.Running || v.State.Status != "exited" {
				stopped = false
			}
			if v.State.ExitCode != 0 {
				cleanExit = false
			}
		}
		if stopped {
			// A deliberate stop can end the process by signal. Report a nonzero
			// spontaneous exit as a failed application health observation.
			deliberate := false
			if n := len(j.Operations); n > 0 {
				last := j.Operations[n-1]
				deliberate = last.SourceSHA256 == r.RequestSHA256 && last.Operation.Action == "stop" && last.Result != nil && last.Result.State == "succeeded" && len(last.Before) == len(status.Containers)
				if deliberate {
					for i, c := range status.Containers {
						before := last.Before[i]
						if before.Container != c.ID || !before.StartedAt.Equal(c.State.StartedAt) {
							deliberate = false
							break
						}
					}
				}
			}
			if cleanExit || deliberate {
				state = "stopped"
			} else {
				state = "unhealthy"
			}
		} else {
			if r.Recovery == "health_failed_rolled_back" {
				state = "previous_healthy"
			}
			health := actual.Compose.Health
			// Runtime is a point-in-time observation. Deployment and restart retain
			// the full retry policy when deciding whether to accept a new version.
			if health.Kind != "none" {
				health.Attempts = 1
			}
			e = client.VerifyReady(ctx, id, q.Platform.Architecture, *cfg, health)
			if errors.Is(e, projectcompose.ErrUnhealthy) {
				state = "unhealthy"
				e = nil
			}
		}
	}
	if e != nil {
		return result, "", e
	}
	result, e = r.ResultReceipt()
	return result, state, e
}

func RunComposeOperation(ctx context.Context, root *os.Root, o Owner, q projectrunner.FileRequest, op projectrunner.FileOperation, client *projectcompose.Client, resolve bool) (projectrunner.FileOperationResult, error) {
	var zero projectrunner.FileOperationResult
	if client == nil || op.Validate(q) != nil || q.Compose == nil || !o.matches(q) {
		return zero, ErrScope
	}
	current := func() error {
		if e := ctx.Err(); e != nil {
			return e
		}
		now := time.Now().UTC()
		expired := !now.Before(op.Deadline)
		if now.Before(op.IssuedAt) || resolve != expired {
			return ErrConflict
		}
		return nil
	}
	if e := current(); e != nil {
		return zero, e
	}
	dir, e := lock(ctx, root)
	if e != nil {
		return zero, e
	}
	defer dir.Close()
	j, e := read(root, o)
	if e != nil {
		return zero, e
	}
	r, cfg, actual, e := composeOperationSource(ctx, root, o, j, q)
	if e != nil {
		return zero, e
	}
	if r.Recovery == "health_failed_removed" {
		return zero, ErrConflict
	}
	id := projectcompose.Identity{ProjectID: o.ProjectID, UnitID: o.UnitID}
	var entry *ComposeOperationRecord
	if n := len(j.Operations); n > 0 {
		last := &j.Operations[n-1]
		if last.Operation.ID == op.ID {
			if last.Operation != op || last.SourceSHA256 != r.RequestSHA256 {
				return zero, ErrConflict
			}
			if last.Result != nil {
				return *last.Result, nil
			}
			if !resolve {
				return zero, ErrUnknown
			}
			entry = last
		} else if last.Result == nil {
			return zero, ErrUnknown
		}
	}
	if entry == nil {
		if op.LeaseEpoch <= j.Epoch || len(j.Operations) >= maxRecords {
			return zero, ErrConflict
		}
		record := ComposeOperationRecord{SourceRevision: q.ExpectedRevision + 1, SourceSHA256: r.RequestSHA256, Operation: op}
		if !resolve {
			record.Before, _, e = client.OperationEvidence(ctx, id, q.Platform.Architecture, *cfg)
			if e != nil {
				return zero, e
			}
		}
		j.Operations = append(j.Operations, record)
		j.Epoch = op.LeaseEpoch
		entry = &j.Operations[len(j.Operations)-1]
		if !resolve {
			if e = current(); e != nil {
				return zero, e
			}
			if e = save(root, dir, j, false); e != nil {
				return zero, e
			}
			if e = current(); e != nil {
				return zero, e
			}
			if e = client.Operate(ctx, id, q.Platform.Architecture, *cfg, op.Action); e != nil {
				return zero, e
			}
		}
	}
	result := projectrunner.FileOperationResult{ID: op.ID, Action: op.Action, LeaseEpoch: op.LeaseEpoch, SourceSHA256: r.RequestSHA256, State: "succeeded"}
	if len(entry.Before) == 0 {
		// No intent existed at expiry. The fenced journal proves non-admission.
		result.State = "failed"
		result.Reason = "operation_not_applied"
	} else if e = client.VerifyOperation(ctx, id, q.Platform.Architecture, *cfg, actual.Compose.Health, op.Action, entry.Before); e != nil {
		return zero, e
	}
	if e = current(); e != nil {
		return zero, e
	}
	result.ObservedAt = time.Now().UTC()
	entry.Result = &result
	if e = save(root, dir, j, false); e != nil {
		return zero, e
	}
	return result, nil
}
