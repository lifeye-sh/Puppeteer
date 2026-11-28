// Package projectscm manages explicitly owned native Windows services.
package projectscm

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	ErrInvalid     = errors.New("invalid managed Windows service definition")
	ErrUnsupported = errors.New("Windows service manager unavailable")
	ErrDenied      = errors.New("Windows service deployment requires LocalSystem")
	ErrConflict    = errors.New("Windows service ownership or definition changed")
	ErrBusy        = errors.New("Windows service is not quiescent")
	ErrUncertain   = errors.New("Windows service operation requires reconciliation")
	ErrFailed      = errors.New("Windows service did not reach requested state")
)

type Identity struct{ ProjectID, UnitID, Name string }
type Spec struct {
	Identity            Identity
	DisplayName         string
	Executable          string
	Arguments           []string
	Account             string
	StartMode           string
	StartTimeoutSeconds int
	StopTimeoutSeconds  int
}
type Receipt struct {
	Identity Identity
	SHA256   string
}
type Definition struct {
	Spec        Spec
	Receipt     Receipt
	CommandLine string
	Description string
}
type Snapshot struct {
	State           string
	ProcessID       uint32
	Win32ExitCode   uint32
	ServiceExitCode uint32
}

var idPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var namePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
var devicePattern = regexp.MustCompile(`^(CON|PRN|AUX|NUL|COM[1-9¹²³]|LPT[1-9¹²³])$`)

func validID(s string) bool {
	return idPattern.MatchString(s) && s != "00000000-0000-0000-0000-000000000000"
}
func text(s string) bool { return utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0 }
func (i Identity) valid() bool {
	return validID(i.ProjectID) && validID(i.UnitID) && namePattern.MatchString(i.Name)
}
func (i Identity) Valid() bool         { return i.valid() }
func (i Identity) ServiceName() string { return "nt-pdr-" + i.UnitID + "-" + i.Name }
func executablePath(s string) bool {
	if len(s) < 8 || len(s) > 2048 || s[0] < 'A' || s[0] > 'Z' || s[1:3] != `:\` || !strings.HasSuffix(strings.ToLower(s), ".exe") || !text(s) || strings.ContainsAny(s[3:], `/:*?"<>|%`) {
		return false
	}
	for _, part := range strings.Split(s[3:], `\`) {
		if part == "" || part == "." || part == ".." || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || devicePattern.MatchString(strings.ToUpper(strings.SplitN(part, ".", 2)[0])) {
			return false
		}
	}
	return true
}

// Quote each argument with the Windows backslash/quote convention, including an
// executable containing spaces. No cmd.exe, PowerShell or environment expansion.
func quote(s string) string {
	var out strings.Builder
	out.WriteByte('"')
	slashes := 0
	for _, r := range s {
		if r == '\\' {
			slashes++
			continue
		}
		if r == '"' {
			out.WriteString(strings.Repeat(`\`, slashes*2+1))
		} else {
			out.WriteString(strings.Repeat(`\`, slashes))
		}
		out.WriteRune(r)
		slashes = 0
	}
	out.WriteString(strings.Repeat(`\`, slashes*2))
	out.WriteByte('"')
	return out.String()
}
func Render(s Spec) (Definition, error) {
	if !s.Identity.valid() || !executablePath(s.Executable) || len(s.Arguments) > 64 || !text(s.DisplayName) || len([]rune(s.DisplayName)) < 1 || len([]rune(s.DisplayName)) > 120 || strings.TrimSpace(s.DisplayName) != s.DisplayName ||
		(s.Account != "LocalService" && s.Account != "NetworkService") ||
		(s.StartMode != "automatic" && s.StartMode != "manual" && s.StartMode != "delayed-auto") ||
		s.StartTimeoutSeconds < 1 || s.StartTimeoutSeconds > 3600 || s.StopTimeoutSeconds < 1 || s.StopTimeoutSeconds > 600 {
		return Definition{}, ErrInvalid
	}
	args := []string{quote(s.Executable)}
	for _, a := range s.Arguments {
		if !text(a) || len(a) > 2048 || strings.ContainsRune(a, '%') {
			return Definition{}, ErrInvalid
		}
		args = append(args, quote(a))
	}
	command := strings.Join(args, " ")
	// Bound UTF-16 as well as UTF-8; SCM stores a Windows command line.
	units := 0
	for _, r := range command {
		units++
		if r > 0xffff {
			units++
		}
	}
	if units > 30000 {
		return Definition{}, ErrInvalid
	}
	s.Arguments = append([]string{}, s.Arguments...)
	raw, _ := json.Marshal(s)
	sum := sha256.Sum256(raw)
	r := Receipt{Identity: s.Identity, SHA256: hex.EncodeToString(sum[:])}
	return Definition{Spec: s, Receipt: r, CommandLine: command, Description: "Next Terminal project=" + s.Identity.ProjectID + " unit=" + s.Identity.UnitID + " sha256=" + r.SHA256}, nil
}
