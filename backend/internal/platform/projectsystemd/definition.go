// Package projectsystemd manages explicitly owned system services. It is an
// internal privileged adapter, not an authorization or deployment state machine.
package projectsystemd

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	ErrInvalid     = errors.New("invalid managed service definition")
	ErrUnsupported = errors.New("managed system services require Linux")
	ErrDenied      = errors.New("managed service requires root and a non-root application account")
	ErrConflict    = errors.New("managed service definition changed or already exists")
	ErrExternal    = errors.New("service has external configuration or ownership")
	ErrBusy        = errors.New("service must be quiescent before this operation")
	ErrUncertain   = errors.New("service operation outcome requires inspection")
	ErrFailed      = errors.New("service did not reach the requested state")
)

const maxDefinition = 128 << 10

type Identity struct{ ProjectID, UnitID, Name string }
type Spec struct {
	Identity                                Identity
	Executable                              string
	Arguments                               []string
	WorkingDirectory                        string
	EnvironmentFile                         string `json:"EnvironmentFile,omitempty"`
	CaptureLogs                             bool   `json:"CaptureLogs,omitempty"`
	PersistentData                          bool   `json:"PersistentData,omitempty"`
	User, Group, Restart                    string
	StartTimeoutSeconds, StopTimeoutSeconds int
	MemoryMaxBytes                          int64
	TasksMax, CPUQuotaPercent               int
}
type Receipt struct {
	Identity Identity
	SHA256   string
}
type Definition struct {
	Receipt Receipt
	Content string
}
type Snapshot struct {
	Name, LoadState, ActiveState, SubState, FragmentPath, UnitFileState string
	Result, InvocationID, ControlGroup                                  string
	MainPID, ControlPID, NRestarts                                      uint64
	NeedDaemonReload                                                    bool
	Job                                                                 string
}

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var namePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
var accountPattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
var digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func validID(id string) bool {
	return uuidPattern.MatchString(id) && id != "00000000-0000-0000-0000-000000000000"
}
func (i Identity) valid() bool {
	return validID(i.ProjectID) && validID(i.UnitID) && namePattern.MatchString(i.Name)
}
func (i Identity) ServiceName() string    { return "nt-pdr-" + i.UnitID + "-" + i.Name + ".service" }
func (i Identity) StateDirectory() string { return "/var/lib/nt-pdr-" + i.UnitID + "-" + i.Name }
func (i Identity) header() string {
	return "# Next Terminal project=" + i.ProjectID + " unit=" + i.UnitID + "\n"
}
func (r Receipt) valid() bool  { return r.Identity.valid() && digestPattern.MatchString(r.SHA256) }
func digest(raw []byte) string { s := sha256.Sum256(raw); return hex.EncodeToString(s[:]) }
func textOK(s string) bool     { return utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0 }
func absolute(p string) bool {
	return len(p) > 1 && len(p) <= 2048 && strings.HasPrefix(p, "/") && path.Clean(p) == p && textOK(p) && strings.TrimSpace(p) == p && !strings.ContainsAny(p, "\\$\"")
}
func quote(s string) string {
	// systemd specifiers and ExecStart environment expansion are separate from
	// word quoting. Both must be escaped; this is not shell escaping.
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "\"", "\\\"")
	s = strings.ReplaceAll(s, "%", "%%")
	s = strings.ReplaceAll(s, "$", "$$")
	return "\"" + s + "\""
}

func Render(s Spec) (Definition, error) {
	var out Definition
	if !s.Identity.valid() || !absolute(s.Executable) || !absolute(s.WorkingDirectory) || !accountPattern.MatchString(s.User) || s.User == "root" || s.Group != "" && (!accountPattern.MatchString(s.Group) || s.Group == "root") || s.Restart != "no" && s.Restart != "on-failure" && s.Restart != "always" || s.StartTimeoutSeconds < 1 || s.StartTimeoutSeconds > 3600 || s.StopTimeoutSeconds < 1 || s.StopTimeoutSeconds > 600 || s.MemoryMaxBytes < 16<<20 || s.MemoryMaxBytes > 1<<40 || s.TasksMax < 1 || s.TasksMax > 4096 || s.CPUQuotaPercent < 1 || s.CPUQuotaPercent > 6400 || len(s.Arguments) > 64 {
		return out, ErrInvalid
	}
	args := []string{quote(s.Executable)}
	if s.EnvironmentFile != "" && (!absolute(s.EnvironmentFile) || strings.ContainsAny(s.EnvironmentFile, "*?[]")) {
		return out, ErrInvalid
	}
	total := 0
	for _, a := range s.Arguments {
		total += len(a)
		if len(a) > 2048 || !textOK(a) || total > 65536 {
			return out, ErrInvalid
		}
		args = append(args, quote(a))
	}
	var b strings.Builder
	b.WriteString(s.Identity.header())
	fmt.Fprintf(&b, "[Unit]\nDescription=Next Terminal %s\nStartLimitIntervalSec=60\nStartLimitBurst=5\n\n[Service]\nType=exec\nUser=%s\n", s.Identity.Name, s.User)
	if s.Group != "" {
		fmt.Fprintf(&b, "Group=%s\n", s.Group)
	}
	if s.PersistentData {
		fmt.Fprintf(&b, "StateDirectory=%s\nStateDirectoryMode=0700\n", path.Base(s.Identity.StateDirectory()))
	}
	if s.EnvironmentFile != "" {
		// EnvironmentFile takes one literal absolute path, not an ExecStart word.
		// Quoting would become part of the path on supported systemd versions.
		fmt.Fprintf(&b, "EnvironmentFile=%s\n", strings.ReplaceAll(s.EnvironmentFile, "%", "%%"))
	}
	fmt.Fprintf(&b, "WorkingDirectory=%s\nExecStart=%s\nRestart=%s\nRestartSec=1s\nTimeoutStartSec=%ds\nTimeoutStopSec=%ds\n", strings.ReplaceAll(s.WorkingDirectory, "%", "%%"), strings.Join(args, " "), s.Restart, s.StartTimeoutSeconds, s.StopTimeoutSeconds)
	output := "null"
	if s.CaptureLogs {
		output = "journal"
	}
	fmt.Fprintf(&b, "KillMode=control-group\nSendSIGKILL=yes\nNoNewPrivileges=yes\nPrivateTmp=yes\nProtectSystem=strict\nProtectHome=yes\nCapabilityBoundingSet=\nAmbientCapabilities=\nUMask=0077\nMemoryMax=%d\nTasksMax=%d\nCPUQuota=%d%%\nStandardOutput=%s\nStandardError=%s\n", s.MemoryMaxBytes, s.TasksMax, s.CPUQuotaPercent, output, output)
	if s.CaptureLogs {
		b.WriteString("LogRateLimitIntervalSec=30s\nLogRateLimitBurst=1000\n")
	}
	b.WriteString("\n[Install]\nWantedBy=multi-user.target\n")
	out.Content = b.String()
	if len(out.Content) > maxDefinition {
		return Definition{}, ErrInvalid
	}
	out.Receipt = Receipt{Identity: s.Identity, SHA256: digest([]byte(out.Content))}
	return out, nil
}
