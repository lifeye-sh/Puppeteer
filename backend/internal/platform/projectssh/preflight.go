// Package projectssh defines the read-only stdin/stdout contract of the
// release helper. The SSH exec request always contains the same command.
package projectssh

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"io"
	"path"
	"puppeteer/backend/internal/platform/projectrunner"
	"strings"
	"time"
	"unicode"
)

const Command = "/opt/puppeteer-agent/nt-agent --ssh-preflight"
const Protocol = "linux-ssh-preflight.v1"

var ErrInvalid = errors.New("invalid Linux SSH preflight message")

type Request struct {
	Protocol      string    `json:"protocol"`
	QueryID       string    `json:"queryId"`
	Snapshot      string    `json:"snapshot"`
	Directory     string    `json:"directory"`
	Architecture  string    `json:"architecture"`
	RequiredBytes int64     `json:"requiredBytes"`
	IssuedAt      time.Time `json:"issuedAt"`
	Deadline      time.Time `json:"deadline"`
}

func (q Request) Valid(now time.Time) bool {
	id, e := uuid.Parse(q.QueryID)
	sum, err := hex.DecodeString(q.Snapshot)
	validID := e == nil && id != uuid.Nil && id.String() == q.QueryID
	validDigest := err == nil && len(sum) == sha256.Size && hex.EncodeToString(sum) == q.Snapshot
	validDirectory := path.IsAbs(q.Directory) && q.Directory != "/" && path.Clean(q.Directory) == q.Directory &&
		len(q.Directory) <= 2048 && strings.IndexFunc(q.Directory, unicode.IsControl) < 0
	validWindow := q.Deadline.After(q.IssuedAt) && q.Deadline.Sub(q.IssuedAt) <= 20*time.Second &&
		!now.Before(q.IssuedAt) && now.Before(q.Deadline)
	return validID && validDigest && validDirectory && validWindow && q.Protocol == Protocol &&
		(q.Architecture == "amd64" || q.Architecture == "arm64") && q.RequiredBytes > 0 && q.RequiredBytes <= 1<<30
}
func (q Request) Digest() string {
	b, _ := json.Marshal(q)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

type Evidence struct {
	QueryID      string    `json:"queryId"`
	Digest       string    `json:"requestSha256"`
	ObservedAt   time.Time `json:"observedAt"`
	Architecture string    `json:"architecture"`
	Directory    string    `json:"directory"`
	Writable     bool      `json:"writable"`
	FreeBytes    int64     `json:"freeBytes"`
	Systemd      bool      `json:"systemd"`
	DockerCLI    bool      `json:"dockerCLI"`
}

func (e Evidence) Valid(q Request) bool {
	knownArchitecture := e.Architecture == "amd64" || e.Architecture == "arm64" || e.Architecture == "other"
	knownDirectory := e.Directory == "present" || e.Directory == "missing" || e.Directory == "unavailable"
	spaceConsistent := e.FreeBytes >= 0 && (e.Directory == "present" || !e.Writable && e.FreeBytes == 0)
	return e.QueryID == q.QueryID && e.Digest == q.Digest() && q.Valid(e.ObservedAt) &&
		knownArchitecture && knownDirectory && spaceConsistent
}
func Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	raw, err := io.ReadAll(io.LimitReader(in, 8193))
	if err != nil {
		return err
	}
	var q Request
	if len(raw) > 8192 || projectrunner.DecodeBounded(raw, &q) != nil || !q.Valid(time.Now().UTC()) {
		return ErrInvalid
	}
	ctx, cancel := context.WithDeadline(ctx, q.Deadline)
	defer cancel()
	e, err := collect(ctx, q)
	if err != nil {
		return err
	}
	e.ObservedAt = time.Now().UTC()
	e.QueryID = q.QueryID
	e.Digest = q.Digest()
	if !e.Valid(q) || ctx.Err() != nil {
		return ErrInvalid
	}
	return json.NewEncoder(out).Encode(e)
}
