package projectsystemd

import (
	"encoding/json"
	"errors"
)

var (
	ErrJournal     = errors.New("invalid service operation journal")
	ErrJournalFull = errors.New("service operation journal capacity reached")
)

const maxOperations = 128
const maxJournalBytes = 4 << 20

// OperationRequest is trusted local input, not an authenticated network message.
// ExpectedRevision counts admitted operations, including unresolved operations.
type OperationRequest struct {
	RequestID        string   `json:"requestId"`
	RunID            string   `json:"runId"`
	StepID           string   `json:"stepId"`
	PlanSHA256       string   `json:"planSha256"`
	ExpectedRevision int64    `json:"expectedRevision"`
	Operation        string   `json:"operation"`
	Previous         *Receipt `json:"previous,omitempty"`
	Spec             *Spec    `json:"spec,omitempty"`
}

// Receipt is the intended definition, also when an operation is unresolved.
// A succeeded record proves adapter completion, not application health.
type OperationRecord struct {
	Request     OperationRequest `json:"request"`
	State       string           `json:"state"`
	Receipt     Receipt          `json:"receipt"`
	Snapshot    *Snapshot        `json:"snapshot,omitempty"`
	FailureCode string           `json:"failureCode,omitempty"`
}

type OperationView struct {
	Identity Identity          `json:"identity"`
	Revision int64             `json:"revision"`
	Records  []OperationRecord `json:"records"`
}

type operationJournal struct {
	Version int `json:"version"`
	OperationView
}

func (r OperationRequest) desired(identity Identity) (Receipt, error) {
	if !identity.valid() || !validID(r.RequestID) || !validID(r.RunID) || !validID(r.StepID) || !digestPattern.MatchString(r.PlanSHA256) || r.ExpectedRevision < 0 {
		return Receipt{}, ErrInvalid
	}
	if r.Previous != nil && (!r.Previous.valid() || r.Previous.Identity != identity) {
		return Receipt{}, ErrInvalid
	}
	switch r.Operation {
	case "install", "replace":
		if r.Spec == nil || r.Spec.Identity != identity || (r.Operation == "install") != (r.Previous == nil) {
			return Receipt{}, ErrInvalid
		}
		d, err := Render(*r.Spec)
		return d.Receipt, err
	case "start", "stop", "reload":
		if r.Spec != nil || r.Previous == nil {
			return Receipt{}, ErrInvalid
		}
		return *r.Previous, nil
	default:
		return Receipt{}, ErrInvalid
	}
}

func sameRequest(a, b OperationRequest) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func (j operationJournal) validate(identity Identity) error {
	if j.Version != 1 || j.Identity != identity || !identity.valid() || j.Revision != int64(len(j.Records)) || len(j.Records) > maxOperations {
		return ErrJournal
	}
	seen := map[string]bool{}
	for i, record := range j.Records {
		r, err := record.Request.desired(identity)
		if err != nil || record.Receipt != r || record.Request.ExpectedRevision != int64(i) || seen[record.Request.RequestID] {
			return ErrJournal
		}
		seen[record.Request.RequestID] = true
		switch record.State {
		case "succeeded":
			if record.Snapshot == nil || record.Snapshot.Name != identity.ServiceName() || record.FailureCode != "" {
				return ErrJournal
			}
		case "running", "unknown":
			if i != len(j.Records)-1 || record.Snapshot != nil || record.State == "running" && record.FailureCode != "" || record.State == "unknown" && record.FailureCode != "operation_unconfirmed" {
				return ErrJournal
			}
		default:
			return ErrJournal
		}
	}
	return nil
}

func unresolved(record OperationRecord) OperationRecord {
	record.State = "unknown"
	record.Snapshot = nil
	record.FailureCode = "operation_unconfirmed"
	return record
}
