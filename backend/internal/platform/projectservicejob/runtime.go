package projectservicejob

import (
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

const RuntimeStream = "project-systemd.runtime.v1"

type RuntimeQuery StatusQuery

func (q RuntimeQuery) Validate() error {
	if q.Type != RuntimeStream {
		return ErrInvalid
	}
	s := StatusQuery(q)
	s.Type = StatusStream
	return s.Validate()
}
func (q RuntimeQuery) Fresh(now time.Time) error {
	if e := q.Validate(); e != nil {
		return e
	}
	return StatusQuery(q).timing().Fresh(now)
}
func DecodeRuntimeQuery(raw []byte) (RuntimeQuery, error) {
	var q RuntimeQuery
	if e := projectrunner.DecodeBounded(raw, &q); e != nil {
		return q, e
	}
	return q, q.Validate()
}

// RuntimeReceipt is an observation, not a replacement deployment outcome.
type RuntimeReceipt struct {
	QueryID         string    `json:"queryId"`
	ConnectionEpoch int64     `json:"connectionEpoch"`
	ObservedAt      time.Time `json:"observedAt"`
	Receipt         Receipt   `json:"receipt"`
	ActiveState     string    `json:"activeState"`
	StartupEnabled  bool      `json:"startupEnabled"`
	StartupMatches  bool      `json:"startupMatches"`
	MainPID         uint64    `json:"mainPid"`
	Restarts        uint64    `json:"restarts"`
	Health          string    `json:"health"`
}

func (r RuntimeReceipt) Validate(s Scope, q RuntimeQuery) error {
	if q.Validate() != nil {
		return ErrInvalid
	}
	if r.ActiveState != "active" && r.ActiveState != "inactive" && r.ActiveState != "failed" {
		return ErrInvalid
	}
	switch r.Health {
	case "healthy", "unhealthy", "not_configured":
		if r.ActiveState != "active" || r.MainPID == 0 {
			return ErrInvalid
		}
	case "not_running":
		if r.ActiveState == "active" || r.MainPID != 0 {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	status := StatusQuery(q)
	status.Type = StatusStream
	return (StatusReceipt{QueryID: r.QueryID, ConnectionEpoch: r.ConnectionEpoch, ObservedAt: r.ObservedAt, Receipt: r.Receipt}).Validate(s, status)
}
func DecodeRuntimeReceipt(raw []byte, s Scope, q RuntimeQuery) (RuntimeReceipt, error) {
	var r RuntimeReceipt
	if e := projectrunner.DecodeBounded(raw, &r); e != nil {
		return r, e
	}
	return r, r.Validate(s, q)
}
