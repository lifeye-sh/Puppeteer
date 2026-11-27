package projectrunner

import "time"

const FileOperationStream = "project-files.operation.v1"
const FileOperationResolveStream = "project-files.operation-resolve.v1"

type FileOperation struct {
	ID         string    `json:"id"`
	ActorID    string    `json:"actorId"`
	Action     string    `json:"action"`
	LeaseEpoch int64     `json:"leaseEpoch"`
	IssuedAt   time.Time `json:"issuedAt"`
	Deadline   time.Time `json:"deadline"`
}

func (o FileOperation) Validate(source FileRequest) error {
	if source.Validate() != nil || source.Compose == nil && source.IIS == nil || !validID(o.ID) || !validID(o.ActorID) || o.LeaseEpoch <= source.Binding.LeaseEpoch || !validTime(o.IssuedAt) || !validTime(o.Deadline) || !o.Deadline.After(o.IssuedAt) || o.Deadline.Sub(o.IssuedAt) > 2*time.Minute {
		return ErrInvalid
	}
	if o.Action != "start" && o.Action != "stop" && o.Action != "restart" {
		return ErrInvalid
	}
	return nil
}

type FileOperationResult struct {
	ID           string    `json:"id"`
	Action       string    `json:"action"`
	SourceSHA256 string    `json:"sourceSha256"`
	LeaseEpoch   int64     `json:"leaseEpoch"`
	State        string    `json:"state"`
	Reason       string    `json:"reason,omitempty"`
	ObservedAt   time.Time `json:"observedAt"`
}

func (r FileOperationResult) Validate(source FileRequest, op FileOperation) error {
	digest, err := source.Digest()
	if err != nil || op.Validate(source) != nil || r.ID != op.ID || r.Action != op.Action || r.LeaseEpoch != op.LeaseEpoch || r.SourceSHA256 != digest || !validTime(r.ObservedAt) || r.ObservedAt.Before(op.IssuedAt) {
		return ErrInvalid
	}
	if !(r.State == "succeeded" && r.Reason == "" || r.State == "failed" && r.Reason == "operation_not_applied") {
		return ErrInvalid
	}
	return nil
}

type FileOperationMessage struct {
	Type            string        `json:"type"`
	ConnectionEpoch int64         `json:"connectionEpoch"`
	QueryID         string        `json:"queryId"`
	Source          FileRequest   `json:"source"`
	Operation       FileOperation `json:"operation"`
	IssuedAt        time.Time     `json:"issuedAt"`
	Deadline        time.Time     `json:"deadline"`
}

func (m FileOperationMessage) Fresh(now time.Time) error {
	if !validID(m.QueryID) || m.ConnectionEpoch < 1 || m.Operation.Validate(m.Source) != nil || !validTime(m.IssuedAt) || !validTime(m.Deadline) || !m.Deadline.After(m.IssuedAt) || now.Before(m.IssuedAt) || !now.Before(m.Deadline) {
		return ErrExpired
	}
	switch m.Type {
	case FileOperationStream:
		if !m.IssuedAt.Equal(m.Operation.IssuedAt) || !m.Deadline.Equal(m.Operation.Deadline) {
			return ErrInvalid
		}
	case FileOperationResolveStream:
		if m.IssuedAt.Before(m.Operation.Deadline) || m.Deadline.Sub(m.IssuedAt) > 30*time.Second {
			return ErrExpired
		}
	default:
		return ErrInvalid
	}
	return nil
}

type FileOperationResponse struct {
	QueryID         string              `json:"queryId"`
	ConnectionEpoch int64               `json:"connectionEpoch"`
	ObservedAt      time.Time           `json:"observedAt"`
	Result          FileOperationResult `json:"result"`
}

func (r FileOperationResponse) Validate(m FileOperationMessage) error {
	if m.Fresh(r.ObservedAt) != nil || r.QueryID != m.QueryID || r.ConnectionEpoch != m.ConnectionEpoch || r.Result.ObservedAt.After(r.ObservedAt) {
		return ErrInvalid
	}
	return r.Result.Validate(m.Source, m.Operation)
}
