// Package projecthostprep operates only on host components explicitly
// provisioned by the machine administrator. Wire messages never carry paths.
package projecthostprep

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

const Stream = "project.host-preparation.v1"

var ErrInvalid = errors.New("invalid shared host preparation")
var ErrSource = errors.New("host component source or identity unavailable")
var digestPattern = regexp.MustCompile("^[0-9a-f]{64}$")
var versionPattern = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9.+:~_-]{0,78}$")
var productCode = regexp.MustCompile("^[{][0-9A-F]{8}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{12}[}]$")
var dotnetPackage = regexp.MustCompile("^(aspnetcore|dotnet)-runtime-[0-9]{1,2}[.][0-9]$")
var debLibrary = regexp.MustCompile("^lib[a-z0-9][a-z0-9+.~-]{1,70}$")

type Scope struct {
	ProjectID   string `json:"projectId"`
	UnitID      string `json:"unitId"`
	Kind        string `json:"kind"`
	Package     string `json:"package"`
	Version     string `json:"version,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	ProductCode string `json:"productCode,omitempty"`
}

func validID(s string) bool {
	id, e := uuid.Parse(s)
	return e == nil && id != uuid.Nil && id.String() == s
}
func (s Scope) Valid(platform string) bool {
	if !validID(s.ProjectID) || !validID(s.UnitID) {
		return false
	}
	switch s.Kind {
	case "windows-feature":
		return platform == "windows" && slices.Contains([]string{"IIS-WebServerRole", "IIS-StaticContent", "IIS-ASPNET45", "NetFx4Extended-ASPNET45"}, s.Package) && s.SHA256 == "" && s.Version == "" && s.ProductCode == ""
	case "windows-runtime-msi":
		return platform == "windows" && slices.Contains([]string{"nodejs", "python", "dotnet", "java", "go"}, s.Package) && versionPattern.MatchString(s.Version) && productCode.MatchString(s.ProductCode) && digestPattern.MatchString(s.SHA256)
	case "debian-runtime":
		return platform == "linux" && (slices.Contains([]string{"nodejs", "python3", "golang-go", "default-jre-headless"}, s.Package) || dotnetPackage.MatchString(s.Package)) && versionPattern.MatchString(s.Version) && s.ProductCode == "" && digestPattern.MatchString(s.SHA256)
	case "debian-library":
		return platform == "linux" && debLibrary.MatchString(s.Package) && versionPattern.MatchString(s.Version) && s.ProductCode == "" && digestPattern.MatchString(s.SHA256)
	}
	return false
}
func (s Scope) Digest() string {
	b, _ := json.Marshal(s)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

type Local struct {
	Directory string `json:"directory"`
	Scope     Scope  `json:"scope"`
}

func (l Local) Valid(platform string) bool {
	return l.Scope.Valid(platform) && filepath.IsAbs(l.Directory) && filepath.Clean(l.Directory) == l.Directory && filepath.Dir(l.Directory) != l.Directory
}

type Message struct {
	Type      string    `json:"type"`
	Operation string    `json:"operation"`
	RequestID string    `json:"requestId"`
	QueryID   string    `json:"queryId"`
	AgentID   string    `json:"agentId"`
	AssetID   string    `json:"assetId"`
	Scope     Scope     `json:"scope"`
	PlanSHA   string    `json:"planSha256"`
	Epoch     int64     `json:"connectionEpoch"`
	IssuedAt  time.Time `json:"issuedAt"`
	Deadline  time.Time `json:"deadline"`
}

func (m Message) Valid(platform string, now time.Time) bool {
	return m.Type == Stream && (m.Operation == "apply" || m.Operation == "check") && validID(m.RequestID) && validID(m.QueryID) && validID(m.AgentID) && validID(m.AssetID) && m.Scope.Valid(platform) && digestPattern.MatchString(m.PlanSHA) && m.Epoch > 0 && !m.IssuedAt.After(now.Add(5*time.Second)) && m.Deadline.After(now) && m.Deadline.After(m.IssuedAt) && m.Deadline.Sub(m.IssuedAt) <= 8*time.Minute
}

type Receipt struct {
	QueryID   string `json:"queryId"`
	RequestID string `json:"requestId"`
	PlanSHA   string `json:"planSha256"`
	ScopeSHA  string `json:"scopeSha256"`
	State     string `json:"state"`
}

func (r Receipt) Valid(m Message) bool {
	return r.QueryID == m.QueryID && r.RequestID == m.RequestID && r.PlanSHA == m.PlanSHA && r.ScopeSHA == m.Scope.Digest() && slices.Contains([]string{"ready", "waiting_restart", "unknown", "source_unavailable", "not_received"}, r.State)
}

type journal interface {
	create(string, []byte) error
	read(string) ([]byte, error)
	close() error
}
type attempt struct {
	Plan, Scope, Boot string
	Rejected          bool `json:",omitempty"`
}

// Before invoking the OS installer write and sync a permanent claim. A retry
// (including a new connection) can only observe a previously claimed request.
func Execute(ctx context.Context, l Local, m Message, platform string) (Receipt, error) {
	if platform != runtime.GOOS || !m.Valid(platform, time.Now().UTC()) || !l.Valid(platform) || m.Scope != l.Scope {
		return Receipt{}, ErrInvalid
	}
	j, err := openJournal(l.Directory)
	if err != nil {
		return Receipt{}, err
	}
	defer j.close()
	out := Receipt{QueryID: m.QueryID, RequestID: m.RequestID, PlanSHA: m.PlanSHA, ScopeSHA: l.Scope.Digest(), State: "unknown"}
	name := m.RequestID + ".json"
	raw, err := j.read(name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return out, err
	}
	if err == nil && len(raw) == 0 {
		return out, ErrInvalid
	}
	boot, err := bootID(ctx)
	if err != nil {
		return out, err
	}
	var prior attempt
	if len(raw) > 0 {
		if json.Unmarshal(raw, &prior) != nil || prior.Plan != m.PlanSHA || prior.Scope != out.ScopeSHA || !digestPattern.MatchString(prior.Boot) {
			return out, ErrInvalid
		}
		if prior.Rejected {
			out.State = "source_unavailable"
			return out, nil
		}
	} else if m.Operation == "check" {
		out.State = "not_received"
		return out, nil
	}
	state, err := inspect(ctx, l)
	if err != nil {
		return out, err
	}
	if len(raw) > 0 {
		marker, e := j.read(m.RequestID + ".restart")
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return out, e
		}
		out.State, e = observedAfterClaim(state, prior.Boot, boot, marker, e == nil)
		return out, e
	}
	var source string
	if state != "ready" && state != "waiting_restart" && l.Scope.Kind != "windows-feature" {
		suffix := ".deb"
		if l.Scope.Kind == "windows-runtime-msi" {
			suffix = ".msi"
		}
		source = filepath.Join(l.Directory, l.Scope.SHA256+suffix)
		err = verifySource(ctx, source, l.Scope.SHA256)
		if err == nil {
			err = verifyPackage(ctx, l, source)
		}
	}
	rejected := err != nil
	raw, _ = json.Marshal(attempt{Plan: m.PlanSHA, Scope: out.ScopeSHA, Boot: boot, Rejected: rejected})
	if err = j.create(name, raw); err != nil {
		return out, err
	}
	if rejected {
		out.State = "source_unavailable"
		return out, nil
	}
	if state == "ready" {
		out.State = state
		return out, nil
	}
	if state != "waiting_restart" {
		state, err = install(ctx, l, source)
		if err != nil {
			return out, nil
		}
	}
	if state == "waiting_restart" {
		if err = j.create(m.RequestID+".restart", []byte(boot)); err != nil {
			return out, err
		}
		out.State = state
		return out, nil
	}
	state, err = inspect(ctx, l)
	if err == nil && (state == "ready" || state == "waiting_restart") {
		out.State = state
	}
	return out, nil
}
func observedAfterClaim(state, initialBoot, currentBoot string, marker []byte, hasMarker bool) (string, error) {
	if hasMarker {
		if string(marker) != initialBoot {
			return "", ErrInvalid
		}
		if currentBoot == initialBoot {
			return "waiting_restart", nil
		}
	}
	if state == "ready" || state == "waiting_restart" {
		return state, nil
	}
	return "unknown", nil
}
func verifySource(ctx context.Context, path, want string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 1<<30 {
		return ErrSource
	}
	f, err := os.Open(path)
	if err != nil {
		return ErrSource
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 64<<10)
	var total int64
	for {
		if err = ctx.Err(); err != nil {
			return err
		}
		n, e := f.Read(buf)
		total += int64(n)
		if total > info.Size() {
			return ErrSource
		}
		h.Write(buf[:n])
		if e == io.EOF {
			break
		}
		if e != nil {
			return ErrSource
		}
	}
	if total != info.Size() || hex.EncodeToString(h.Sum(nil)) != want {
		return ErrSource
	}
	return nil
}
func nativeBoot(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 128 {
		return "", fmt.Errorf("host boot identity unavailable")
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:]), nil
}
