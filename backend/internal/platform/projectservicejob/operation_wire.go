package projectservicejob

import (
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

const OperationStatusStream = "project-systemd.operation-status.v1"
const OperationResolveStream = "project-systemd.operation-resolve.v1"

type OperationMessage struct {
	Type            string           `json:"type"`
	ConnectionEpoch int64            `json:"connectionEpoch"`
	QueryID         string           `json:"queryId"`
	ScopeSHA256     string           `json:"scopeSha256"`
	Source          Request          `json:"source"`
	Request         OperationRequest `json:"request"`
	IssuedAt        time.Time        `json:"issuedAt"`
	Deadline        time.Time        `json:"deadline"`
}

func (m OperationMessage) Validate(s Scope) error {
	digest, e := s.Digest()
	if e != nil || digest != m.ScopeSHA256 || m.ConnectionEpoch < 1 || !projectreleaseID(m.QueryID) || m.Source.Validate(s) != nil || m.Request.Validate(s) != nil {
		return ErrInvalid
	}
	source, e := m.Source.Digest(s)
	q, b := m.Request, m.Source.Files.Binding
	if e != nil || source != q.SourceSHA256 || b.RunID != q.SourceRunID || b.PlanID != q.Binding.PlanID || b.PlanSHA256 != q.Binding.PlanSHA256 || m.Source.Files.Platform != q.Platform {
		return ErrInvalid
	}
	limit := 5 * time.Minute
	if m.Type == OperationStatusStream || m.Type == OperationResolveStream {
		limit = 15 * time.Second
	} else if m.Type != OperationStream {
		return ErrInvalid
	}
	_, a := m.IssuedAt.Zone()
	_, z := m.Deadline.Zone()
	if a != 0 || z != 0 || m.IssuedAt.Year() < 2000 || m.Deadline.Year() >= 10000 || !m.Deadline.After(m.IssuedAt) || m.Deadline.Sub(m.IssuedAt) > limit {
		return ErrInvalid
	}
	if m.Type == OperationStream && (m.IssuedAt.Before(q.IssuedAt) || m.Deadline.After(q.Deadline)) {
		return ErrInvalid
	}
	if m.Type == OperationResolveStream && m.IssuedAt.Before(q.Deadline) {
		return ErrInvalid
	}
	return nil
}
func (m OperationMessage) Fresh(s Scope, now time.Time) error {
	if e := m.Validate(s); e != nil {
		return e
	}
	if now.Before(m.IssuedAt) || !now.Before(m.Deadline) {
		return projectrunner.ErrExpired
	}
	return nil
}

type OperationResponse struct {
	QueryID         string          `json:"queryId"`
	ConnectionEpoch int64           `json:"connectionEpoch"`
	ObservedAt      time.Time       `json:"observedAt"`
	Record          OperationRecord `json:"record"`
}

func (r OperationResponse) Validate(s Scope, m OperationMessage) error {
	if m.Validate(s) != nil || r.QueryID != m.QueryID || r.ConnectionEpoch != m.ConnectionEpoch || r.ObservedAt.Before(m.IssuedAt) || !r.ObservedAt.Before(m.Deadline) || r.Record.FinishedAt == nil || r.Record.FinishedAt.After(r.ObservedAt) || r.Record.State != projectrunner.Succeeded && r.Record.State != projectrunner.Failed {
		return ErrInvalid
	}
	if r.Record.ResolvedAt != nil && m.Type != OperationResolveStream {
		return ErrInvalid
	}
	if m.Type == OperationResolveStream && r.Record.ResolvedAt == nil {
		return ErrInvalid
	}
	return r.Record.Validate(s, m.Request)
}
