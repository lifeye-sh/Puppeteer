package projectrunner

import "time"

const FileRuntimeStream = "project-files.runtime.v1"
const FileStatusStream = "project-files.status.v1"
const FileReconcileStream = "project-files.reconcile.v1"

// This bounded query carries a new nonce and deadline, independent of the
// expired execution lease. Status queries only read; reconcile queries may
// complete the execution journal after verifying an already activated payload.
type FileStatusQuery struct {
	Type            string      `json:"type"`
	ConnectionEpoch int64       `json:"connectionEpoch"`
	QueryID         string      `json:"queryId"`
	Request         FileRequest `json:"request"`
	IssuedAt        time.Time   `json:"issuedAt"`
	Deadline        time.Time   `json:"deadline"`
}

func (q FileStatusQuery) Validate() error {
	if (q.Type != FileStatusStream && q.Type != FileReconcileStream && q.Type != FileRuntimeStream) || q.ConnectionEpoch < 1 || !validID(q.QueryID) || q.Request.Validate() != nil || !validTime(q.IssuedAt) || !validTime(q.Deadline) || !q.Deadline.After(q.IssuedAt) || q.Deadline.Sub(q.IssuedAt) > 30*time.Second {
		return ErrInvalid
	}
	return nil
}
func (q FileStatusQuery) Fresh(now time.Time) error {
	if err := q.Validate(); err != nil {
		return err
	}
	if now.Before(q.IssuedAt) || !now.Before(q.Deadline) {
		return ErrExpired
	}
	return nil
}
func DecodeFileStatusQuery(raw []byte) (FileStatusQuery, error) {
	var q FileStatusQuery
	if err := decode(raw, &q); err != nil {
		return q, err
	}
	return q, q.Validate()
}

type FileStatusReceipt struct {
	RuntimeState    string      `json:"runtimeState,omitempty"`
	QueryID         string      `json:"queryId"`
	ConnectionEpoch int64       `json:"connectionEpoch"`
	ObservedAt      time.Time   `json:"observedAt"`
	Receipt         FileReceipt `json:"receipt"`
}

func (r FileStatusReceipt) Validate(q FileStatusQuery) error {
	if q.Validate() != nil || r.QueryID != q.QueryID || r.ConnectionEpoch != q.ConnectionEpoch || !validTime(r.ObservedAt) || r.ObservedAt.Before(q.IssuedAt) || !r.ObservedAt.Before(q.Deadline) {
		return ErrDenied
	}
	if q.Type == FileRuntimeStream {
		if q.Request.Compose == nil && q.Request.IIS == nil {
			return ErrDenied
		}
		switch r.RuntimeState {
		case "stopped", "unhealthy":
			if r.Receipt.Reason == "health_failed_removed" {
				return ErrDenied
			}
		case "healthy":
			if r.Receipt.State != Succeeded {
				return ErrDenied
			}
		case "previous_healthy":
			if r.Receipt.Reason != "health_failed_rolled_back" {
				return ErrDenied
			}
		case "removed":
			if r.Receipt.Reason != "health_failed_removed" {
				return ErrDenied
			}
		default:
			return ErrDenied
		}
	} else if r.RuntimeState != "" {
		return ErrDenied
	}
	if r.Receipt.ConfirmedAt.After(r.ObservedAt) || r.Receipt.FinishedAt.After(r.ObservedAt) {
		return ErrDenied
	}
	return r.Receipt.Validate(q.Request)
}
func DecodeFileStatusReceipt(raw []byte, q FileStatusQuery) (FileStatusReceipt, error) {
	var r FileStatusReceipt
	if err := decode(raw, &r); err != nil {
		return r, err
	}
	return r, r.Validate(q)
}
