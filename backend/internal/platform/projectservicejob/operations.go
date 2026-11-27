package projectservicejob

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

const OperationStream = "project-systemd.operation.v1"
const MaxOperations = 128

// Operations refer only to the currently installed healthy deployment. They
// cannot carry replacement commands, paths, variables or service definitions.
type OperationRequest struct {
	Binding          projectrunner.Binding  `json:"binding"`
	UnitID           string                 `json:"unitId"`
	Platform         projectrunner.Platform `json:"platform"`
	Action           string                 `json:"action"`
	SourceRunID      string                 `json:"sourceRunId"`
	SourceSHA256     string                 `json:"sourceSha256"`
	SourceRevision   int64                  `json:"sourceRevision"`
	DefinitionSHA256 string                 `json:"definitionSha256"`
	ExpectedRevision int64                  `json:"expectedRevision"`
	IssuedAt         time.Time              `json:"issuedAt"`
	Deadline         time.Time              `json:"deadline"`
}

func (q OperationRequest) Validate(s Scope) error {
	b := q.Binding
	if s.Validate() != nil || b.Protocol != OperationStream || b.LeaseEpoch < 1 || b.ProjectID != s.Owner.ProjectID || b.TargetID != s.Owner.TargetID || b.RunnerID != s.Owner.RunnerID || q.UnitID != s.Owner.UnitID || q.Platform.OS != "linux" || !q.Platform.Known() || !hashOK(b.PlanSHA256) || !hashOK(q.SourceSHA256) || !hashOK(q.DefinitionSHA256) {
		return ErrInvalid
	}
	for _, id := range []string{b.RequestID, b.ProjectID, b.PlanID, b.RunID, b.TargetID, b.StepID, b.ActorID, b.RunnerID, q.SourceRunID} {
		if !projectreleaseID(id) {
			return ErrInvalid
		}
	}
	if q.Action != "start" && q.Action != "stop" && q.Action != "restart" || q.SourceRevision < 1 || q.SourceRevision > maxRecords || q.ExpectedRevision < 0 || q.ExpectedRevision >= MaxOperations {
		return ErrInvalid
	}
	_, offset := q.IssuedAt.Zone()
	_, endOffset := q.Deadline.Zone()
	if q.IssuedAt.Year() < 2000 || q.Deadline.Year() >= 10000 || offset != 0 || endOffset != 0 || !q.Deadline.After(q.IssuedAt) || q.Deadline.Sub(q.IssuedAt) > 5*time.Minute {
		return ErrInvalid
	}
	return nil
}
func (q OperationRequest) Fresh(s Scope, now time.Time) error {
	if e := q.Validate(s); e != nil {
		return e
	}
	if now.Before(q.IssuedAt) || !now.Before(q.Deadline) {
		return projectrunner.ErrExpired
	}
	return nil
}
func (q OperationRequest) Digest(s Scope) (string, error) {
	if e := q.Validate(s); e != nil {
		return "", e
	}
	raw, e := json.Marshal(q)
	if e != nil {
		return "", e
	}
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:]), nil
}
func (q OperationRequest) stepNames() []string {
	switch q.Action {
	case "stop":
		return []string{"stop"}
	case "start":
		return []string{"start", "health"}
	default:
		return []string{"stop", "start", "health"}
	}
}

type OperationRecord struct {
	NotStarted       bool                `json:"notStarted,omitempty"`
	ResolvedAt       *time.Time          `json:"resolvedAt,omitempty"`
	ResolutionHealth string              `json:"resolutionHealth,omitempty"`
	Request          OperationRequest    `json:"request"`
	RequestSHA256    string              `json:"requestSha256"`
	Revision         int64               `json:"revision"`
	State            projectrunner.State `json:"state"`
	Reason           string              `json:"reason"`
	StartedAt        time.Time           `json:"startedAt"`
	FinishedAt       *time.Time          `json:"finishedAt,omitempty"`
	Steps            []Step              `json:"steps"`
	ActiveState      string              `json:"activeState,omitempty"`
	MainPID          uint64              `json:"mainPid,omitempty"`
}

func (r OperationRecord) Validate(s Scope, q OperationRequest) error {
	digest, e := q.Digest(s)
	if e != nil {
		return e
	}
	own, e := r.Request.Digest(s)
	if e != nil || own != digest || r.RequestSHA256 != digest || r.Revision != q.ExpectedRevision+1 || r.Steps == nil {
		return ErrInvalid
	}
	if r.NotStarted {
		if !r.StartedAt.IsZero() || len(r.Steps) != 0 || r.ResolvedAt == nil || r.Reason != "not_received_verified" {
			return ErrInvalid
		}
	} else if r.StartedAt.Before(q.IssuedAt) || !r.StartedAt.Before(q.Deadline) {
		return ErrInvalid
	}
	names := q.stepNames()
	if len(r.Steps) > len(names) {
		return ErrInvalid
	}
	previous := r.StartedAt
	for i, step := range r.Steps {
		if step.Name != names[i] || step.StartedAt.Before(previous) || !step.StartedAt.Before(q.Deadline) {
			return ErrInvalid
		}
		if step.FinishedAt == nil {
			if i != len(r.Steps)-1 || step.State != "running" {
				return ErrInvalid
			}
			previous = step.StartedAt
		} else {
			if step.FinishedAt.Before(step.StartedAt) || !step.FinishedAt.Before(q.Deadline) || step.State != "succeeded" && (step.State != "failed" || step.Name != "health") {
				return ErrInvalid
			}
			previous = *step.FinishedAt
		}
	}
	if r.ResolvedAt != nil {
		if r.State != projectrunner.Failed || r.NotStarted && r.Reason != "not_received_verified" || !r.NotStarted && r.Reason != "interrupted_verified" || r.FinishedAt == nil || !r.FinishedAt.Equal(*r.ResolvedAt) || r.ResolvedAt.Before(q.Deadline) || r.ResolvedAt.Before(previous) || r.ResolvedAt.Year() >= 10000 {
			return ErrInvalid
		}
		_, offset := r.ResolvedAt.Zone()
		if offset != 0 {
			return ErrInvalid
		}
		if r.ActiveState == "active" {
			if r.MainPID == 0 || r.ResolutionHealth != "healthy" && r.ResolutionHealth != "unhealthy" && r.ResolutionHealth != "not_configured" {
				return ErrInvalid
			}
		} else if r.ActiveState != "inactive" && r.ActiveState != "failed" || r.MainPID != 0 || r.ResolutionHealth != "not_running" {
			return ErrInvalid
		}
		return nil
	}
	if r.ResolutionHealth != "" {
		return ErrInvalid
	}
	if r.State == projectrunner.Running || r.State == projectrunner.Unknown {
		if r.FinishedAt != nil || r.ActiveState != "" || r.MainPID != 0 || r.State == projectrunner.Running && r.Reason != "" || r.State == projectrunner.Unknown && r.Reason != "operation_unconfirmed" {
			return ErrInvalid
		}
		return nil
	}
	if r.State != projectrunner.Succeeded && r.State != projectrunner.Failed || r.FinishedAt == nil || r.FinishedAt.Before(previous) || !r.FinishedAt.Before(q.Deadline) || len(r.Steps) != len(names) {
		return ErrInvalid
	}
	for _, step := range r.Steps {
		if step.FinishedAt == nil {
			return ErrInvalid
		}
	}
	if r.State == projectrunner.Succeeded {
		if r.Reason != "" {
			return ErrInvalid
		}
		for _, step := range r.Steps {
			if step.State != "succeeded" {
				return ErrInvalid
			}
		}
		if q.Action == "stop" {
			if r.ActiveState != "inactive" && r.ActiveState != "failed" || r.MainPID != 0 {
				return ErrInvalid
			}
		} else if r.ActiveState != "active" || r.MainPID == 0 {
			return ErrInvalid
		}
	} else {
		if q.Action == "stop" || r.Reason != "health_failed" || r.Steps[len(r.Steps)-1].State != "failed" || r.ActiveState != "active" && r.ActiveState != "inactive" && r.ActiveState != "failed" {
			return ErrInvalid
		}
	}
	return nil
}
func (j journal) operationBlocked() bool {
	if len(j.Operations) == 0 {
		return false
	}
	last := j.Operations[len(j.Operations)-1]
	return last.State == projectrunner.Running || last.State == projectrunner.Unknown
}
func (j journal) validateOperations(s Scope, epoch int64, seen map[string]bool) (int64, error) {
	if len(j.Operations) > MaxOperations || j.OperationRevision != int64(len(j.Operations)) {
		return 0, ErrInvalid
	}
	var prior int64
	epochs := map[int64]bool{}
	for _, r := range j.Records {
		epochs[r.Request.Files.Binding.LeaseEpoch] = true
	}
	for i, r := range j.Operations {
		q := r.Request
		b := q.Binding
		if r.Validate(s, q) != nil || q.ExpectedRevision != int64(i) || q.SourceRevision > j.Revision || b.LeaseEpoch <= prior || seen[b.RequestID] || epochs[b.LeaseEpoch] {
			return 0, ErrInvalid
		}
		source := j.Records[q.SourceRevision-1]
		if source.State != projectrunner.Succeeded && source.State != projectrunner.Failed || source.Current == nil || source.Installed == nil || source.Current.Definition != source.Installed.Definition || source.RequestSHA256 != q.SourceSHA256 || source.Request.Files.Binding.RunID != q.SourceRunID || source.Request.Files.Binding.PlanID != b.PlanID || source.Request.Files.Binding.PlanSHA256 != b.PlanSHA256 || source.Current.Definition.SHA256 != q.DefinitionSHA256 || source.Request.Files.Binding.LeaseEpoch >= b.LeaseEpoch || source.Request.Files.Platform != q.Platform {
			return 0, ErrInvalid
		}
		if q.SourceRevision < j.Revision && b.LeaseEpoch >= j.Records[q.SourceRevision].Request.Files.Binding.LeaseEpoch {
			return 0, ErrInvalid
		}
		if (r.State == projectrunner.Unknown || r.State == projectrunner.Running) && (i != len(j.Operations)-1 || b.LeaseEpoch < epoch) {
			return 0, ErrInvalid
		}
		seen[b.RequestID] = true
		epochs[b.LeaseEpoch] = true
		prior = b.LeaseEpoch
		epoch = max(epoch, b.LeaseEpoch)
	}
	if len(j.Records) > 0 {
		last := j.Records[len(j.Records)-1]
		if (last.State == projectrunner.Running || last.State == projectrunner.Unknown) && epoch != last.Request.Files.Binding.LeaseEpoch {
			return 0, ErrInvalid
		}
	}
	return epoch, nil
}
