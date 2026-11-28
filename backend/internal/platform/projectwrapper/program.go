package projectwrapper

import (
	"puppeteer/backend/internal/platform/artifactzip"
	"strings"
	"unicode/utf8"
)

// Program describes the approved application, before a manifest is available.
// Paths remain relative to the immutable payload; no external runtime or shell
// is inferred. A self-contained runtime may be included in that payload.
type Program struct {
	Executable       string   `json:"executable"`
	WorkingDirectory string   `json:"workingDirectory"`
	Arguments        []string `json:"arguments"`
	Environment      []string `json:"environment"`
	MaxProcesses     uint32   `json:"maxProcesses"`
}

func (p Program) Validate() error {
	if p.MaxProcesses < 1 || p.MaxProcesses > 128 || len(p.Arguments) > 64 || len(p.Environment) > 128 || !artifactzip.PortableName(p.Executable) || !strings.HasSuffix(strings.ToLower(p.Executable), ".exe") || p.WorkingDirectory != "." && !artifactzip.PortableName(p.WorkingDirectory) {
		return ErrInvalid
	}
	total := 0
	seen := map[string]bool{}
	for _, values := range [][]string{p.Arguments, p.Environment} {
		for _, value := range values {
			total += len(value)
			if !utf8.ValidString(value) || strings.ContainsRune(value, 0) || len(value) > 8192 {
				return ErrInvalid
			}
		}
	}
	for _, value := range p.Environment {
		key, _, ok := strings.Cut(value, "=")
		upper := strings.ToUpper(key)
		if !ok || !envPattern.MatchString(key) || seen[upper] {
			return ErrInvalid
		}
		seen[upper] = true
	}
	if total > 65536 {
		return ErrInvalid
	}
	return nil
}

func (c Config) Program() Program {
	return Program{c.Executable, c.WorkingDirectory, c.Arguments, c.Environment, c.MaxProcesses}
}
