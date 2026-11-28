package projectwindowsjob

import (
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectwrapper"
	"reflect"
	"time"
)

const ExecutionStream = "project-windows.execute.v1"
const OutputStream = "project-windows.output.v1"

type ServiceOutput struct {
	Body      []byte `json:"body"`
	Truncated bool   `json:"truncated"`
	ProcessID uint32 `json:"processId"`
}

const ExecutionRuntimeStream = "project-windows.execute.runtime.v1"
const ExecutionStatusStream = "project-windows.execute.status.v1"
const ExecutionResolveStream = "project-windows.execute.resolve.v1"

type ExecutionMessage struct {
	Operation       *Operation        `json:"operation,omitempty"`
	Type            string            `json:"type"`
	ConnectionEpoch int64             `json:"connectionEpoch"`
	ScopeSHA256     string            `json:"scopeSha256"`
	QueryID         string            `json:"queryId"`
	Request         PreparedExecution `json:"request"`
	IssuedAt        time.Time         `json:"issuedAt"`
	Deadline        time.Time         `json:"deadline"`
}

func (m ExecutionMessage) Validate() error {
	if !serviceFiles(m.Request.Preparation.Files) {
		return ErrInvalid
	}
	q := m.Request
	f := q.Preparation.Files
	id, err := uuid.Parse(m.QueryID)
	if err != nil || id == uuid.Nil || id.String() != m.QueryID || m.ConnectionEpoch < 1 || !hashOK(m.ScopeSHA256) || f.Validate() != nil || f.Platform.OS != "windows" || !hashOK(q.Preparation.RequestSHA256) || !hashOK(q.ConfigSHA256) || !hashOK(q.ManifestSHA256) {
		return ErrInvalid
	}
	if (m.Type == OperationStream || m.Type == OperationResolveStream) != (m.Operation != nil) {
		return ErrInvalid
	}
	if o := m.Operation; o != nil {
		if !o.valid() || o.LeaseEpoch <= f.Binding.LeaseEpoch {
			return ErrInvalid
		}
		if m.Type == OperationStream {
			if m.IssuedAt != o.IssuedAt || m.Deadline != o.Deadline {
				return ErrInvalid
			}
			return nil
		}
		if m.IssuedAt.Before(o.Deadline) {
			return ErrInvalid
		}
	}
	if m.Type == ExecutionStream {
		if m.IssuedAt != f.IssuedAt || m.Deadline != f.Deadline {
			return ErrInvalid
		}
		return nil
	}
	if m.Type != ExecutionStatusStream && m.Type != ExecutionResolveStream && m.Type != ExecutionRuntimeStream && m.Type != OperationResolveStream && m.Type != OutputStream {
		return ErrInvalid
	}
	clock := projectrunner.FileStatusQuery{Type: projectrunner.FileStatusStream, ConnectionEpoch: m.ConnectionEpoch, QueryID: m.QueryID, Request: f, IssuedAt: m.IssuedAt, Deadline: m.Deadline}
	if clock.Validate() != nil || m.Deadline.Sub(m.IssuedAt) > 15*time.Second || m.Type == ExecutionResolveStream && m.IssuedAt.Before(f.Deadline) {
		return ErrInvalid
	}
	return nil
}
func (m ExecutionMessage) Fresh(now time.Time) error {
	if err := m.Validate(); err != nil {
		return err
	}
	if now.Before(m.IssuedAt) || !now.Before(m.Deadline) {
		return projectrunner.ErrExpired
	}
	return nil
}
func DecodeExecutionMessage(raw []byte) (ExecutionMessage, error) {
	var m ExecutionMessage
	if err := projectrunner.DecodeBounded(raw, &m); err != nil {
		return m, err
	}
	return m, m.Validate()
}

type ExecutionVersion struct {
	AttemptID      string `json:"attemptId"`
	ArtifactSHA256 string `json:"artifactSha256"`
	ConfigSHA256   string `json:"configSha256"`
	ManifestSHA256 string `json:"manifestSha256"`
}

func executionVersion(v *Version) *ExecutionVersion {
	if v == nil {
		return nil
	}
	return &ExecutionVersion{v.Publication.Source.AttemptID, v.Publication.Source.ArtifactSHA256, v.ConfigSHA256, v.Publication.ManifestSHA256}
}
func (v ExecutionVersion) valid() bool {
	id, e := uuid.Parse(v.AttemptID)
	return e == nil && id != uuid.Nil && id.String() == v.AttemptID && hashOK(v.ArtifactSHA256) && hashOK(v.ConfigSHA256) && hashOK(v.ManifestSHA256)
}

type ExecutionReceipt struct {
	Output          *ServiceOutput        `json:"output,omitempty"`
	Operation       *OperationResult      `json:"operation,omitempty"`
	Runtime         *RuntimeObservation   `json:"runtime,omitempty"`
	Retention       string                `json:"retention,omitempty"`
	Type            string                `json:"type"`
	QueryID         string                `json:"queryId"`
	ConnectionEpoch int64                 `json:"connectionEpoch"`
	ScopeSHA256     string                `json:"scopeSha256"`
	RequestSHA256   string                `json:"requestSha256"`
	Binding         projectrunner.Binding `json:"binding"`
	Revision        int64                 `json:"revision"`
	State           projectrunner.State   `json:"state"`
	Reason          string                `json:"reason"`
	Steps           []Step                `json:"steps"`
	Installed       *ExecutionVersion     `json:"installed,omitempty"`
	Current         *ExecutionVersion     `json:"current,omitempty"`
	StartedAt       time.Time             `json:"startedAt"`
	FinishedAt      *time.Time            `json:"finishedAt,omitempty"`
	ObservedAt      time.Time             `json:"observedAt"`
	Resolution      *Resolution           `json:"resolution,omitempty"`
}

func NewExecutionReceipt(s Scope, m ExecutionMessage, r Record, observed time.Time) (ExecutionReceipt, error) {
	if m.Request.Validate(s) != nil || r.Request.Validate(s) != nil || !m.Request.matches(r) || r.RequestSHA256 != digest(r.Request) {
		return ExecutionReceipt{}, ErrInvalid
	}
	state := r.State
	if state == projectrunner.Running {
		state = projectrunner.Unknown
	}
	out := ExecutionReceipt{Type: m.Type, QueryID: m.QueryID, ConnectionEpoch: m.ConnectionEpoch, ScopeSHA256: m.ScopeSHA256, RequestSHA256: digest(m.Request), Binding: r.Request.Files.Binding, Revision: r.Request.Files.ExpectedRevision + 1, State: state, Reason: r.Reason, Steps: append([]Step{}, r.Steps...), Installed: executionVersion(r.Installed), Current: executionVersion(r.Current), StartedAt: r.StartedAt, FinishedAt: r.FinishedAt, ObservedAt: observed, Resolution: r.Resolution}
	out.Output = r.Output
	out.Operation = r.Operation
	out.Runtime = r.Runtime
	out.Retention = r.Retention
	if out.Retention == "" && r.Request.Desired.RetainVersions > 0 && state == projectrunner.Succeeded {
		out.Retention = "pending"
	}
	return out, out.Validate(s, m)
}
func (r ExecutionReceipt) Validate(s Scope, m ExecutionMessage) error {
	if r.Retention != "" && (r.State != projectrunner.Succeeded || r.Retention != "complete" && r.Retention != "pending") {
		return ErrInvalid
	}
	if (m.Type == OutputStream) != (r.Output != nil) {
		return ErrInvalid
	}
	if o := r.Output; o != nil && (o.ProcessID == 0 || !(projectwrapper.Output{Text: string(o.Body)}).Valid()) {
		return ErrInvalid
	}
	if (m.Operation != nil) != (r.Operation != nil) {
		return ErrInvalid
	}
	if o := r.Operation; o != nil {
		if o.validate() != nil || o.Operation != *m.Operation || o.State == "unknown" || o.SourceID != r.Binding.RunID || o.Observation.CheckedAt.After(r.ObservedAt) {
			return ErrInvalid
		}
		if m.Type == OperationStream && (o.Reason == "interrupted_verified" || o.Reason == "not_started") {
			return ErrInvalid
		}
	}
	if (m.Type == ExecutionRuntimeStream) != (r.Runtime != nil) {
		return ErrInvalid
	}
	if r.Runtime != nil && (r.Runtime.validate() != nil || r.Runtime.CheckedAt.Before(m.IssuedAt) || r.Runtime.CheckedAt.After(r.ObservedAt)) {
		return ErrInvalid
	}
	scope, err := s.Digest()
	q := m.Request
	f := q.Preparation.Files
	if err != nil || q.Validate(s) != nil || m.Fresh(r.ObservedAt) != nil || scope != m.ScopeSHA256 || r.Type != m.Type || r.QueryID != m.QueryID || r.ConnectionEpoch != m.ConnectionEpoch || r.ScopeSHA256 != scope || r.RequestSHA256 != digest(q) || r.Binding != f.Binding || r.Revision != f.ExpectedRevision+1 || r.StartedAt.Before(f.IssuedAt) || !r.StartedAt.Before(f.Deadline) || r.StartedAt.After(r.ObservedAt) || r.Steps == nil || len(r.Steps) > 10 {
		return ErrInvalid
	}
	for _, v := range []*ExecutionVersion{r.Installed, r.Current} {
		if v != nil && !v.valid() {
			return ErrInvalid
		}
	}
	want := &ExecutionVersion{f.Binding.RequestID, f.ArtifactSHA256, q.ConfigSHA256, q.ManifestSHA256}
	if r.State == projectrunner.Unknown {
		if m.Type != ExecutionStatusStream || r.FinishedAt != nil || r.Resolution != nil || r.Reason != "" && r.Reason != "operation_unconfirmed" {
			return ErrInvalid
		}
	} else {
		if r.State != projectrunner.Succeeded && r.State != projectrunner.Failed || r.FinishedAt == nil || r.FinishedAt.Before(r.StartedAt) || r.FinishedAt.After(r.ObservedAt) {
			return ErrInvalid
		}
		if r.Resolution == nil && !r.FinishedAt.Before(f.Deadline) {
			return ErrInvalid
		}
		if r.Resolution != nil {
			p := r.Resolution
			if m.Type == ExecutionStream || r.State != projectrunner.Failed || r.Reason != "interrupted_verified" || !r.FinishedAt.Equal(p.At) || p.At.Before(f.Deadline) {
				return ErrInvalid
			}
			switch p.State {
			case "absent":
				if p.ProcessID != 0 || p.Health != "not_running" || r.Installed != nil || r.Current != nil {
					return ErrInvalid
				}
			case "stopped":
				if p.ProcessID != 0 || p.Health != "not_running" || r.Installed == nil || r.Current != nil {
					return ErrInvalid
				}
			case "running":
				if p.ProcessID == 0 || r.Installed == nil {
					return ErrInvalid
				}
				if p.Health == "healthy" {
					if !reflect.DeepEqual(r.Current, r.Installed) {
						return ErrInvalid
					}
				} else if p.Health != "unhealthy" || r.Current != nil {
					return ErrInvalid
				}
			default:
				return ErrInvalid
			}
		} else if r.State == projectrunner.Succeeded {
			if r.Reason != "healthy" || !reflect.DeepEqual(r.Current, want) || !reflect.DeepEqual(r.Installed, want) {
				return ErrInvalid
			}
		} else {
			switch r.Reason {
			case "health_failed_stopped":
				if r.Current != nil || !reflect.DeepEqual(r.Installed, want) {
					return ErrInvalid
				}
			case "health_failed_restored":
				if r.Current == nil || !reflect.DeepEqual(r.Installed, r.Current) || r.Current.AttemptID == want.AttemptID {
					return ErrInvalid
				}
			default:
				return ErrInvalid
			}
		}
	}
	if m.Type == ExecutionResolveStream && r.Resolution == nil {
		return ErrInvalid
	}
	sequence := []string{}
	if len(r.Steps) > 0 && r.Steps[0].Name == "stop_previous" {
		if f.ExpectedRevision == 0 {
			return ErrInvalid
		}
		sequence = append(sequence, "stop_previous")
	}
	sequence = append(sequence, "install_candidate", "verify_identity", "start_candidate", "health_candidate")
	hi := len(sequence) - 1
	healthFailed := len(r.Steps) > hi && r.Steps[hi].State == "failed"
	if healthFailed {
		sequence = append(sequence, "stop_candidate")
		if r.Reason == "health_failed_restored" || (r.State == projectrunner.Unknown || r.Resolution != nil) && len(r.Steps) > len(sequence) {
			sequence = append(sequence, "restore_previous", "start_previous", "health_previous")
		}
	}
	if len(r.Steps) > len(sequence) {
		return ErrInvalid
	}
	for i, step := range r.Steps {
		if step.Name != sequence[i] || step.State != "succeeded" && step.State != "failed" && step.State != "running" || step.State == "running" && (i != len(r.Steps)-1 || r.State != projectrunner.Unknown && r.Resolution == nil) || step.State == "failed" && step.Name != "health_candidate" && step.Name != "health_previous" {
			return ErrInvalid
		}
	}
	if r.State != projectrunner.Unknown && r.Resolution == nil {
		if len(r.Steps) != len(sequence) || r.Steps[len(r.Steps)-1].State != "succeeded" || (r.State == projectrunner.Failed) != healthFailed {
			return ErrInvalid
		}
	}
	return nil
}
func DecodeExecutionReceipt(raw []byte, s Scope, m ExecutionMessage) (ExecutionReceipt, error) {
	var r ExecutionReceipt
	if err := projectrunner.DecodeBounded(raw, &r); err != nil {
		return r, err
	}
	return r, r.Validate(s, m)
}
