package projectservicejob

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectsystemd"
	"time"
)

type operationDriver interface {
	Verify(context.Context, Scope, Version) error
	Inspect(context.Context, projectsystemd.Receipt) (projectsystemd.Snapshot, error)
	Start(context.Context, projectsystemd.Receipt) (projectsystemd.Snapshot, error)
	Stop(context.Context, projectsystemd.Receipt) (projectsystemd.Snapshot, error)
	Health(context.Context, Version) error
}

func (nativeDriver) Inspect(ctx context.Context, r projectsystemd.Receipt) (projectsystemd.Snapshot, error) {
	return projectsystemd.Inspect(ctx, r)
}
func ExecuteOperation(ctx context.Context, root *os.Root, s Scope, q OperationRequest, authorize func(context.Context) error) (OperationRecord, error) {
	return executeOperation(ctx, root, s, q, authorize, nativeDriver{})
}

func executeOperation(ctx context.Context, root *os.Root, s Scope, q OperationRequest, authorize func(context.Context) error, d operationDriver) (out OperationRecord, err error) {
	digest, e := q.Digest(s)
	if e != nil || authorize == nil {
		return out, ErrInvalid
	}
	life, cancel := context.WithDeadline(ctx, q.Deadline)
	defer cancel()
	guard := func() error {
		if e := life.Err(); e != nil {
			return e
		}
		if e := q.Fresh(s, time.Now().UTC()); e != nil {
			return e
		}
		return authorize(life)
	}
	if err = guard(); err != nil {
		return out, err
	}
	dir, err := lock(life, root)
	if err != nil {
		return out, err
	}
	defer dir.Close()
	j, err := read(root, s)
	if err != nil {
		return out, err
	}
	for _, r := range j.Operations {
		if r.Request.Binding.RequestID == q.Binding.RequestID {
			if r.RequestSHA256 != digest {
				return out, ErrConflict
			}
			if r.State == projectrunner.Running || r.State == projectrunner.Unknown {
				return r, ErrUnknown
			}
			return r, dir.Sync()
		}
	}
	for _, r := range j.Records {
		if r.Request.Files.Binding.RequestID == q.Binding.RequestID {
			return out, ErrConflict
		}
	}
	if j.operationBlocked() {
		return out, ErrUnknown
	}
	if len(j.Records) == 0 || q.SourceRevision != j.Revision || q.ExpectedRevision != j.OperationRevision || len(j.Operations) >= MaxOperations || q.Binding.LeaseEpoch <= j.Epoch {
		return out, ErrConflict
	}
	source := j.Records[len(j.Records)-1]
	b := source.Request.Files.Binding
	if source.State != projectrunner.Succeeded && source.State != projectrunner.Failed || source.Current == nil || source.Installed == nil || source.Current.Definition != source.Installed.Definition || source.RequestSHA256 != q.SourceSHA256 || b.RunID != q.SourceRunID || b.PlanID != q.Binding.PlanID || b.PlanSHA256 != q.Binding.PlanSHA256 || source.Current.Definition.SHA256 != q.DefinitionSHA256 || source.Request.Files.Platform != q.Platform {
		return out, ErrConflict
	}
	current := *source.Current
	if err = d.Verify(life, s, current); err != nil {
		return out, err
	}
	before, err := d.Inspect(life, current.Definition)
	if err != nil {
		return out, err
	}
	if before.Job != "" || before.NeedDaemonReload || before.ControlPID != 0 || before.UnitFileState != "enabled" && before.UnitFileState != "disabled" || before.ActiveState != "active" && before.ActiveState != "inactive" && before.ActiveState != "failed" {
		return out, ErrConflict
	}
	if err = guard(); err != nil {
		return out, err
	}
	out = OperationRecord{Request: q, RequestSHA256: digest, Revision: j.OperationRevision + 1, State: projectrunner.Running, StartedAt: time.Now().UTC(), Steps: []Step{}}
	j.OperationRevision++
	j.Epoch = q.Binding.LeaseEpoch
	j.Operations = append(j.Operations, out)
	raw, _ := json.Marshal(j)
	if len(raw) > maxJournalBytes-(16<<10) {
		return OperationRecord{}, ErrConflict
	}
	persist := func() error { j.Operations[len(j.Operations)-1] = out; return save(root, dir, j, false) }
	if err = persist(); err != nil {
		return out, errors.Join(ErrUnknown, err)
	}
	defer func() {
		if err != nil {
			out.State = projectrunner.Unknown
			out.Reason = "operation_unconfirmed"
			out.FinishedAt = nil
			out.ActiveState = ""
			out.MainPID = 0
			err = errors.Join(ErrUnknown, err, persist())
		}
	}()
	healthFailed := false
	for _, name := range q.stepNames() {
		if err = guard(); err != nil {
			return out, err
		}
		out.Steps = append(out.Steps, Step{Name: name, State: "running", StartedAt: time.Now().UTC()})
		if err = persist(); err != nil {
			return out, err
		}
		switch name {
		case "stop":
			_, err = d.Stop(life, current.Definition)
		case "start":
			_, err = d.Start(life, current.Definition)
		case "health":
			err = d.Health(life, current)
		}
		if name == "health" && errors.Is(err, projectprocess.ErrHealth) {
			healthFailed = true
			err = nil
		}
		if err != nil {
			return out, err
		}
		if err = guard(); err != nil {
			return out, err
		}
		finished := time.Now().UTC()
		step := &out.Steps[len(out.Steps)-1]
		step.FinishedAt = &finished
		step.State = "succeeded"
		if healthFailed {
			step.State = "failed"
		}
		if err = persist(); err != nil {
			return out, err
		}
	}
	after, err := d.Inspect(life, current.Definition)
	if err != nil {
		return out, err
	}
	if after.Job != "" || after.NeedDaemonReload || after.ControlPID != 0 || after.UnitFileState != before.UnitFileState {
		return out, ErrConflict
	}
	if err = guard(); err != nil {
		return out, err
	}
	out.State = projectrunner.Succeeded
	if healthFailed {
		out.State = projectrunner.Failed
		out.Reason = "health_failed"
	}
	out.ActiveState = after.ActiveState
	out.MainPID = after.MainPID
	finished := time.Now().UTC()
	out.FinishedAt = &finished
	if err = out.Validate(s, q); err != nil {
		return out, err
	}
	if err = persist(); err != nil {
		return out, err
	}
	return out, nil
}
