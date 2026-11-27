package projectwindowsjob

import (
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

// V2 adds not-received tombstones and immutable ready evidence. A v1 peer
// must never be silently treated as supporting these recovery semantics.
const PreparationRecoveryCapability = "project-windows.prepare.recovery.v2"
const PreparationStatusStream = "project-windows.prepare.status.v2"
const PreparationAbandonStream = "project-windows.prepare.abandon.v2"

// A fresh query authorizes access to the immutable original request, even after
// its execution lease expires. It cannot authorize service execution.
type PreparationControl struct {
	Type            string           `json:"type"`
	ConnectionEpoch int64            `json:"connectionEpoch"`
	ScopeSHA256     string           `json:"scopeSha256"`
	QueryID         string           `json:"queryId"`
	Query           PreparationQuery `json:"query"`
	IssuedAt        time.Time        `json:"issuedAt"`
	Deadline        time.Time        `json:"deadline"`
}

func (q PreparationControl) clock() projectrunner.FileStatusQuery {
	return projectrunner.FileStatusQuery{Type: projectrunner.FileStatusStream, ConnectionEpoch: q.ConnectionEpoch, QueryID: q.QueryID, Request: q.Query.Files, IssuedAt: q.IssuedAt, Deadline: q.Deadline}
}
func (q PreparationControl) Validate() error {
	if q.Type != PreparationStatusStream && q.Type != PreparationAbandonStream || !hashOK(q.ScopeSHA256) || !hashOK(q.Query.RequestSHA256) || q.Query.Files.Platform.OS != "windows" || q.clock().Validate() != nil || q.Deadline.Sub(q.IssuedAt) > 15*time.Second {
		return ErrInvalid
	}
	if q.Type == PreparationAbandonStream && q.IssuedAt.Before(q.Query.Files.Deadline) {
		return ErrInvalid
	}
	return nil
}
func (q PreparationControl) Fresh(now time.Time) error {
	if err := q.Validate(); err != nil {
		return err
	}
	return q.clock().Fresh(now)
}
func DecodePreparationControl(raw []byte) (PreparationControl, error) {
	var q PreparationControl
	if err := projectrunner.DecodeBounded(raw, &q); err != nil {
		return q, err
	}
	return q, q.Validate()
}

type PreparationControlReceipt struct {
	Type            string            `json:"type"`
	QueryID         string            `json:"queryId"`
	ConnectionEpoch int64             `json:"connectionEpoch"`
	ScopeSHA256     string            `json:"scopeSha256"`
	ObservedAt      time.Time         `json:"observedAt"`
	Status          PreparationStatus `json:"status"`
}

func (r PreparationControlReceipt) Validate(s Scope, q PreparationControl) error {
	digest, err := s.Digest()
	if err != nil || q.Validate() != nil || q.Query.Validate(s) != nil || digest != q.ScopeSHA256 || r.Type != q.Type || r.QueryID != q.QueryID || r.ConnectionEpoch != q.ConnectionEpoch || r.ScopeSHA256 != q.ScopeSHA256 || q.Fresh(r.ObservedAt) != nil {
		return ErrInvalid
	}
	p, f := r.Status, q.Query.Files
	if p.RequestID != f.Binding.RequestID || p.RequestSHA256 != q.Query.RequestSHA256 {
		return ErrInvalid
	}
	if p.Phase == "not_received" {
		if p.State != "abandoned" || !p.StartedAt.IsZero() || p.FinishedAt != nil {
			return ErrInvalid
		}
	} else if p.StartedAt.Before(f.IssuedAt) || !p.StartedAt.Before(f.Deadline) || p.StartedAt.After(r.ObservedAt) {
		return ErrInvalid
	}
	switch p.Phase {
	case "not_received", "staging", "publishing", "configuring", "complete":
	default:
		return ErrInvalid
	}
	if p.Phase == "complete" {
		if !hashOK(p.ConfigSHA256) || !hashOK(p.ManifestSHA256) {
			return ErrInvalid
		}
	} else if p.ConfigSHA256 != "" || p.ManifestSHA256 != "" {
		return ErrInvalid
	}
	if p.FinishedAt != nil && (p.Phase != "complete" || p.FinishedAt.Before(p.StartedAt) || !p.FinishedAt.Before(f.Deadline) || p.FinishedAt.After(r.ObservedAt)) {
		return ErrInvalid
	}
	switch p.State {
	case "ready":
		if p.Phase != "complete" || p.FinishedAt == nil || p.AbandonedAt != nil {
			return ErrInvalid
		}
	case "unknown":
		if p.FinishedAt != nil || p.AbandonedAt != nil || p.ExecutionState != "" {
			return ErrInvalid
		}
	case "abandoned":
		if p.AbandonedAt == nil || p.AbandonedAt.Before(f.Deadline) || p.AbandonedAt.After(r.ObservedAt) || p.ExecutionState != "" {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	switch p.ExecutionState {
	case "", projectrunner.Unknown, projectrunner.Succeeded, projectrunner.Failed:
	default:
		return ErrInvalid
	}
	if q.Type == PreparationAbandonStream && p.State != "abandoned" {
		return ErrInvalid
	}
	return nil
}

// Execution recovers only immutable preparation evidence. Callers must still
// hold their reservation, check the original lease and authorize execution.
func (r PreparationControlReceipt) Execution(s Scope, q PreparationControl) (PreparedExecution, error) {
	if s.EnvironmentOnly() {
		return PreparedExecution{}, ErrInvalid
	}
	if r.Validate(s, q) != nil || r.Status.State != "ready" || r.Status.ExecutionState != "" {
		return PreparedExecution{}, ErrConflict
	}
	return PreparedExecution{q.Query, r.Status.ConfigSHA256, r.Status.ManifestSHA256}, nil
}
func DecodePreparationControlReceipt(raw []byte, s Scope, q PreparationControl) (PreparationControlReceipt, error) {
	var r PreparationControlReceipt
	if err := projectrunner.DecodeBounded(raw, &r); err != nil {
		return r, err
	}
	return r, r.Validate(s, q)
}
