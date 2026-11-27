package projectservicejob

import (
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

const StatusStream = "project-systemd.status.v1"

type StatusQuery struct {
	Type            string    `json:"type"`
	ConnectionEpoch int64     `json:"connectionEpoch"`
	QueryID         string    `json:"queryId"`
	ScopeSHA256     string    `json:"scopeSha256"`
	Request         Request   `json:"request"`
	IssuedAt        time.Time `json:"issuedAt"`
	Deadline        time.Time `json:"deadline"`
}

func (q StatusQuery) timing() projectrunner.FileStatusQuery {
	return projectrunner.FileStatusQuery{Type: projectrunner.FileStatusStream, ConnectionEpoch: q.ConnectionEpoch, QueryID: q.QueryID, Request: q.Request.Files, IssuedAt: q.IssuedAt, Deadline: q.Deadline}
}
func (q StatusQuery) Validate() error {
	if q.Type != StatusStream || !hashOK(q.ScopeSHA256) {
		return ErrInvalid
	}
	return q.timing().Validate()
}
func (q StatusQuery) Fresh(now time.Time) error {
	if e := q.Validate(); e != nil {
		return e
	}
	return q.timing().Fresh(now)
}
func DecodeStatusQuery(raw []byte) (StatusQuery, error) {
	var q StatusQuery
	if e := projectrunner.DecodeBounded(raw, &q); e != nil {
		return q, e
	}
	return q, q.Validate()
}

type StatusReceipt struct {
	QueryID         string    `json:"queryId"`
	ConnectionEpoch int64     `json:"connectionEpoch"`
	ObservedAt      time.Time `json:"observedAt"`
	Receipt         Receipt   `json:"receipt"`
}

func (r StatusReceipt) Validate(s Scope, q StatusQuery) error {
	if q.Validate() != nil || r.QueryID != q.QueryID || r.ConnectionEpoch != q.ConnectionEpoch || r.ObservedAt.Before(q.IssuedAt) || !r.ObservedAt.Before(q.Deadline) || r.Receipt.FinishedAt.After(r.ObservedAt) {
		return ErrInvalid
	}
	digest, e := s.Digest()
	if e != nil || digest != q.ScopeSHA256 {
		return ErrScope
	}
	return r.Receipt.Validate(s, q.Request)
}
func DecodeStatusReceipt(raw []byte, s Scope, q StatusQuery) (StatusReceipt, error) {
	var r StatusReceipt
	if e := projectrunner.DecodeBounded(raw, &r); e != nil {
		return r, e
	}
	return r, r.Validate(s, q)
}
