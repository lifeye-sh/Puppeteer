package projectfiles

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"puppeteer/backend/internal/platform/artifactzip"
)

const MaxReleaseTransitions = 128
const releaseMetadataLimit = 256 << 10

var (
	ErrReleaseOwner    = errors.New("release root belongs to another project or unit")
	ErrReleaseCapacity = errors.New("release transition history capacity reached")
	ErrReleasePending  = errors.New("release transition requires explicit reconciliation")
	ErrNoActiveRelease = errors.New("no active file release")
)

// ReleaseOwner is a trusted caller's scope assertion, not authentication.
type ReleaseOwner struct {
	ProjectID string `json:"projectId"`
	UnitID    string `json:"unitId"`
}
type SwitchRequest struct {
	RequestID        string       `json:"requestId"`
	Owner            ReleaseOwner `json:"owner"`
	ExpectedRevision int64        `json:"expectedRevision"`
	Action           string       `json:"action"`
	Candidate        *Receipt     `json:"candidate,omitempty"`
}
type ReleaseView struct {
	Owner            ReleaseOwner `json:"owner"`
	Revision         int64        `json:"revision"`
	Current          *Receipt     `json:"current"`
	Previous         *Receipt     `json:"previous"`
	PendingRequestID string       `json:"pendingRequestId,omitempty"`
}
type SwitchResult struct {
	RequestID     string   `json:"requestId"`
	RequestSHA256 string   `json:"requestSha256"`
	Status        string   `json:"status"` // applied or not_applied; never application health.
	Revision      int64    `json:"revision"`
	Current       *Receipt `json:"current"`
	Previous      *Receipt `json:"previous"`
	Replayed      bool     `json:"replayed"`
	Reconciled    bool     `json:"reconciled"`
}
type releaseRecord struct {
	Request SwitchRequest `json:"request"`
	Status  string        `json:"status"`
}
type releaseState struct {
	Version int             `json:"version"`
	Owner   ReleaseOwner    `json:"owner"`
	Records []releaseRecord `json:"records"`
}
type releaseIntent struct {
	Version       int           `json:"version"`
	Request       SwitchRequest `json:"request"`
	BeforeSHA256  string        `json:"beforeSha256"`
	AppliedSHA256 string        `json:"appliedSha256"`
	AbortedSHA256 string        `json:"abortedSha256"`
}

func validReleaseID(id string) bool {
	return idPattern.MatchString(id) && id != "00000000-0000-0000-0000-000000000000"
}
func (o ReleaseOwner) valid() bool { return validReleaseID(o.ProjectID) && validReleaseID(o.UnitID) }
func (r Receipt) valid() bool {
	return r.Input.valid() && hashPattern.MatchString(r.ManifestSHA256) && r.EntryCount >= 1 && r.EntryCount <= artifactzip.MaxEntries && r.FileCount >= 1 && r.FileCount <= r.EntryCount && r.ExpandedSize >= 0 && r.ExpandedSize <= artifactzip.MaxExpandedBytes
}
func (r SwitchRequest) valid() bool {
	if !validReleaseID(r.RequestID) || !r.Owner.valid() || r.ExpectedRevision < 0 || r.ExpectedRevision > MaxReleaseTransitions {
		return false
	}
	return r.Action == "activate" && r.Candidate != nil && r.Candidate.valid() || r.Action == "rollback" && r.Candidate == nil
}
func releaseDigest(v any) string {
	b, _ := json.Marshal(v)
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
func sameReceipt(a, b *Receipt) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
func copyReceipt(r *Receipt) *Receipt {
	if r == nil {
		return nil
	}
	v := *r
	return &v
}

func releaseTarget(view ReleaseView, req SwitchRequest) (*Receipt, error) {
	if !req.valid() {
		return nil, ErrInvalid
	}
	if req.Owner != view.Owner {
		return nil, ErrReleaseOwner
	}
	if req.ExpectedRevision != view.Revision {
		return nil, ErrConflict
	}
	target := req.Candidate
	if req.Action == "rollback" {
		target = view.Previous
	}
	if target == nil || sameReceipt(target, view.Current) {
		return nil, ErrConflict
	}
	return copyReceipt(target), nil
}
func resultFrom(view ReleaseView, record releaseRecord) SwitchResult {
	return SwitchResult{RequestID: record.Request.RequestID, RequestSHA256: releaseDigest(record.Request), Status: record.Status, Revision: view.Revision, Current: copyReceipt(view.Current), Previous: copyReceipt(view.Previous)}
}
func (s releaseState) view() (ReleaseView, error) {
	v := ReleaseView{Owner: s.Owner}
	if s.Version != 1 || !s.Owner.valid() || s.Records == nil || len(s.Records) > MaxReleaseTransitions {
		return v, ErrIntegrity
	}
	seen := map[string]bool{}
	for _, record := range s.Records {
		if seen[record.Request.RequestID] {
			return v, ErrIntegrity
		}
		seen[record.Request.RequestID] = true
		target, err := releaseTarget(v, record.Request)
		if err != nil {
			return v, ErrIntegrity
		}
		switch record.Status {
		case "applied":
			v.Previous, v.Current = copyReceipt(v.Current), target
		case "not_applied":
		default:
			return v, ErrIntegrity
		}
		v.Revision++
	}
	return v, nil
}
func (s releaseState) append(req SwitchRequest, status string) releaseState {
	copyRequest := req
	copyRequest.Candidate = copyReceipt(req.Candidate)
	rows := append([]releaseRecord{}, s.Records...)
	return releaseState{Version: 1, Owner: s.Owner, Records: append(rows, releaseRecord{copyRequest, status})}
}
func (s releaseState) result(id string) (SwitchResult, bool) {
	for i, r := range s.Records {
		if r.Request.RequestID == id {
			prefix := s
			prefix.Records = s.Records[:i+1]
			v, _ := prefix.view()
			return resultFrom(v, r), true
		}
	}
	return SwitchResult{}, false
}

// intentPhase accepts only the exact pre-change, applied or explicitly aborted
// state. It never guesses based on which candidate directory happens to exist.
func intentPhase(state releaseState, intent releaseIntent) (string, releaseState, error) {
	if intent.Version != 1 || !intent.Request.valid() || intent.Request.Owner != state.Owner || !hashPattern.MatchString(intent.BeforeSHA256) || !hashPattern.MatchString(intent.AppliedSHA256) || !hashPattern.MatchString(intent.AbortedSHA256) {
		return "", releaseState{}, ErrIntegrity
	}
	phase := ""
	before := state
	switch releaseDigest(state) {
	case intent.BeforeSHA256:
		phase = "before"
	case intent.AppliedSHA256:
		phase = "applied"
	case intent.AbortedSHA256:
		phase = "not_applied"
	default:
		return "", before, ErrIntegrity
	}
	if phase != "before" {
		if len(state.Records) == 0 {
			return "", before, ErrIntegrity
		}
		last := state.Records[len(state.Records)-1]
		if last.Status != phase || releaseDigest(last.Request) != releaseDigest(intent.Request) {
			return "", before, ErrIntegrity
		}
		before.Records = state.Records[:len(state.Records)-1]
	}
	v, err := before.view()
	if err != nil {
		return "", before, err
	}
	if _, err = releaseTarget(v, intent.Request); err != nil {
		return "", before, ErrIntegrity
	}
	if _, exists := before.result(intent.Request.RequestID); exists || len(before.Records) >= MaxReleaseTransitions {
		return "", before, ErrIntegrity
	}
	if releaseDigest(before) != intent.BeforeSHA256 || releaseDigest(before.append(intent.Request, "applied")) != intent.AppliedSHA256 || releaseDigest(before.append(intent.Request, "not_applied")) != intent.AbortedSHA256 {
		return "", before, ErrIntegrity
	}
	return phase, before, nil
}
