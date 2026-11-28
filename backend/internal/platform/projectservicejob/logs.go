package projectservicejob

import (
	"puppeteer/backend/internal/platform/projectlogs"
	"puppeteer/backend/internal/platform/projectrunner"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const LogsStream = "project-systemd.logs.v1"
const MaxLogBytes = projectlogs.MaxLogBytes

var invocationPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

type LogsQuery StatusQuery

func (q LogsQuery) Validate() error {
	if q.Type != LogsStream {
		return ErrInvalid
	}
	status := StatusQuery(q)
	status.Type = StatusStream
	return status.Validate()
}
func (q LogsQuery) Fresh(now time.Time) error {
	if e := q.Validate(); e != nil {
		return e
	}
	return StatusQuery(q).timing().Fresh(now)
}
func DecodeLogsQuery(raw []byte) (LogsQuery, error) {
	var q LogsQuery
	if e := projectrunner.DecodeBounded(raw, &q); e != nil {
		return q, e
	}
	return q, q.Validate()
}

type LogsReceipt struct {
	QueryID         string    `json:"queryId"`
	ConnectionEpoch int64     `json:"connectionEpoch"`
	ObservedAt      time.Time `json:"observedAt"`
	Receipt         Receipt   `json:"receipt"`
	InvocationID    string    `json:"invocationId"`
	ActiveState     string    `json:"activeState"`
	Text            string    `json:"text"`
	Truncated       bool      `json:"truncated"`
}

func (r LogsReceipt) Validate(s Scope, q LogsQuery) error {
	if q.Validate() != nil || !invocationPattern.MatchString(r.InvocationID) || r.ActiveState != "active" && r.ActiveState != "inactive" && r.ActiveState != "failed" || len(r.Text) > MaxLogBytes || !utf8.ValidString(r.Text) || strings.IndexFunc(r.Text, projectlogs.UnsafeRune) >= 0 {
		return ErrInvalid
	}
	status := StatusQuery(q)
	status.Type = StatusStream
	return (StatusReceipt{QueryID: r.QueryID, ConnectionEpoch: r.ConnectionEpoch, ObservedAt: r.ObservedAt, Receipt: r.Receipt}).Validate(s, status)
}
func DecodeLogsReceipt(raw []byte, s Scope, q LogsQuery) (LogsReceipt, error) {
	var r LogsReceipt
	if e := projectrunner.DecodeBounded(raw, &r); e != nil {
		return r, e
	}
	return r, r.Validate(s, q)
}
func redactLog(text string, values []string) (string, bool) { return projectlogs.Redact(text, values) }
