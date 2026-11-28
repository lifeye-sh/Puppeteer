// Package projectfilejob executes one durable, fenced file-only activation.
// Authentication, target selection and provisioning belong to the caller.
package projectfilejob

import (
	"errors"
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projectcompose"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

var (
	ErrInvalid     = errors.New("invalid file execution journal")
	ErrScope       = errors.New("file execution scope mismatch")
	ErrConflict    = errors.New("file execution revision or lease conflict")
	ErrUnknown     = errors.New("file execution requires reconciliation")
	ErrUnsupported = errors.New("file execution requires Linux")
)

const maxRecords = 128
const maxBytes = 2 << 20

type Owner struct {
	ProjectID string `json:"projectId"`
	UnitID    string `json:"unitId"`
	TargetID  string `json:"targetId"`
	RunnerID  string `json:"runnerId"`
}

func (o Owner) valid() bool {
	for _, v := range []string{o.ProjectID, o.UnitID, o.TargetID, o.RunnerID} {
		id, e := uuid.Parse(v)
		if e != nil || id == uuid.Nil || id.String() != v {
			return false
		}
	}
	return true
}

type Record struct {
	CurrentArtifactSHA256 string                     `json:"currentArtifactSha256,omitempty"`
	Recovery              string                     `json:"recovery,omitempty"`
	Retention             string                     `json:"retention,omitempty"`
	Retirement            string                     `json:"retirement,omitempty"`
	Request               projectrunner.FileRequest  `json:"request"`
	RequestSHA256         string                     `json:"requestSha256"`
	State                 projectrunner.State        `json:"state"`
	Phase                 string                     `json:"phase"`
	StartedAt             time.Time                  `json:"startedAt"`
	FinishedAt            *time.Time                 `json:"finishedAt,omitempty"`
	ConfirmedAt           *time.Time                 `json:"confirmedAt,omitempty"`
	Candidate             *projectfiles.Receipt      `json:"candidate,omitempty"`
	Activation            *projectfiles.SwitchResult `json:"activation,omitempty"`
}
type ComposeOperationRecord struct {
	SourceRevision int64                              `json:"sourceRevision"`
	SourceSHA256   string                             `json:"sourceSha256"`
	Operation      projectrunner.FileOperation        `json:"operation"`
	Before         []projectcompose.ProcessStamp      `json:"before,omitempty"`
	Result         *projectrunner.FileOperationResult `json:"result,omitempty"`
}
type View struct {
	Operations []ComposeOperationRecord `json:"operations,omitempty"`
	Owner      Owner                    `json:"owner"`
	Epoch      int64                    `json:"epoch"`
	Records    []Record                 `json:"records"`
}
type journal struct {
	Version int `json:"version"`
	View
}

func (o Owner) releaseOwner() projectfiles.ReleaseOwner {
	return projectfiles.ReleaseOwner{ProjectID: o.ProjectID, UnitID: o.UnitID}
}
func (o Owner) matches(q projectrunner.FileRequest) bool {
	return o.ProjectID == q.Binding.ProjectID && o.UnitID == q.UnitID && o.TargetID == q.Binding.TargetID && o.RunnerID == q.Binding.RunnerID
}
func (j journal) validate(o Owner) error {
	if !o.valid() || j.Version != 1 || j.Owner != o || j.Records == nil || len(j.Records) > maxRecords || j.Epoch < 0 {
		return ErrInvalid
	}
	var epoch int64
	seen := map[string]bool{}
	for i, r := range j.Records {
		digest, err := r.Request.Digest()
		if err != nil || !o.matches(r.Request) || r.Request.Platform.OS != "linux" || digest != r.RequestSHA256 || seen[r.Request.Binding.RequestID] || r.Request.ExpectedRevision != int64(i) || r.Request.Binding.LeaseEpoch <= epoch || r.StartedAt.Before(r.Request.IssuedAt) || !r.StartedAt.Before(r.Request.Deadline) {
			return ErrInvalid
		}
		seen[r.Request.Binding.RequestID] = true
		epoch = r.Request.Binding.LeaseEpoch
		switch r.Phase {
		case "admitted", "staged", "activated":
		default:
			return ErrInvalid
		}
		if r.Phase == "admitted" && r.Candidate != nil || r.Phase != "admitted" && r.Candidate == nil {
			return ErrInvalid
		}
		if r.Candidate != nil && (r.Candidate.AttemptID != r.Request.Binding.RequestID || r.Candidate.ArtifactSHA256 != r.Request.ArtifactSHA256) {
			return ErrInvalid
		}
		if r.Phase != "activated" && r.Activation != nil {
			return ErrInvalid
		}
		if r.Activation != nil && (r.Activation.RequestID != r.Request.Binding.RequestID || r.Activation.Status != "applied" || r.Activation.Revision != r.Request.ExpectedRevision+1 || r.Activation.Current == nil || *r.Activation.Current != *r.Candidate) {
			return ErrInvalid
		}
		if r.Retirement != "" && (!r.terminal() || (r.Retirement != "retiring" && r.Retirement != "retired") || i >= len(j.Records)-2) {
			return ErrInvalid
		}
		if r.State != projectrunner.Succeeded && r.Retention != "" {
			return ErrInvalid
		}
		if r.Recovery != "" && (r.Request.Compose == nil || r.Phase != "activated" || r.State == projectrunner.Succeeded || (r.Recovery != "health_failed_removed" && r.Recovery != "health_failed_rolled_back")) {
			return ErrInvalid
		}
		switch r.State {
		case projectrunner.Succeeded, projectrunner.Failed:
			if r.Phase != "activated" || r.Activation == nil {
				return ErrInvalid
			}
			if _, err := r.ResultReceipt(); err != nil {
				return ErrInvalid
			}
		case projectrunner.Running:
			if i != len(j.Records)-1 || r.FinishedAt != nil || r.ConfirmedAt != nil {
				return ErrInvalid
			}
		case projectrunner.Unknown:
			if i != len(j.Records)-1 || r.FinishedAt == nil || r.FinishedAt.Before(r.StartedAt) || r.ConfirmedAt != nil {
				return ErrInvalid
			}
		default:
			return ErrInvalid
		}
	}
	if len(j.Operations) > maxRecords {
		return ErrInvalid
	}
	var previous int64
	for i, entry := range j.Operations {
		n := entry.SourceRevision
		if n < 1 || n > int64(len(j.Records)) {
			return ErrInvalid
		}
		source := j.Records[n-1]
		op := entry.Operation
		if source.Request.Compose == nil || !source.terminal() || entry.SourceSHA256 != source.RequestSHA256 || seen[op.ID] || op.Validate(source.Request) != nil || op.LeaseEpoch <= previous || n < int64(len(j.Records)) && op.LeaseEpoch >= j.Records[n].Request.Binding.LeaseEpoch || !projectcompose.ValidProcessStamps(entry.Before) {
			return ErrInvalid
		}
		seen[op.ID] = true
		previous = op.LeaseEpoch
		if entry.Result == nil {
			if i != len(j.Operations)-1 || n != int64(len(j.Records)) || len(entry.Before) == 0 {
				return ErrInvalid
			}
		} else if entry.Result.Validate(source.Request, op) != nil || entry.Result.State == "succeeded" && len(entry.Before) == 0 {
			return ErrInvalid
		}
	}
	if previous > epoch {
		epoch = previous
	}
	if epoch != j.Epoch {
		return ErrInvalid
	}
	return nil
}

func (r Record) terminal() bool {
	return r.State == projectrunner.Succeeded || r.State == projectrunner.Failed
}

func (r Record) ResultReceipt() (projectrunner.FileReceipt, error) {
	if !r.terminal() || r.Candidate == nil || r.Activation == nil {
		return projectrunner.FileReceipt{}, ErrInvalid
	}
	out := projectrunner.FileReceipt{Reason: r.Recovery, CurrentArtifactSHA256: r.CurrentArtifactSHA256, Retention: r.Retention, Binding: r.Request.Binding, RequestSHA256: r.RequestSHA256, State: r.State, Revision: r.Activation.Revision, ManifestSHA256: r.Candidate.ManifestSHA256, StartedAt: r.StartedAt}
	if r.ConfirmedAt != nil {
		if r.FinishedAt != nil {
			return out, ErrInvalid
		}
		out.ConfirmedAt = *r.ConfirmedAt
	} else if r.FinishedAt != nil {
		out.FinishedAt = *r.FinishedAt
	} else {
		return out, ErrInvalid
	}
	return out, out.Validate(r.Request)
}
