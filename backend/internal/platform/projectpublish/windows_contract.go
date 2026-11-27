package projectpublish

import (
	"puppeteer/backend/internal/platform/projectfiles"
	"strconv"
	"strings"
)

// WindowsBinding records the resolved, unit-specific SCM service or IIS pool
// SID. The caller must derive it from the owned OS resource, never a browser's
// arbitrary SID. It is intentionally separate from Linux numeric identities.
type WindowsBinding struct {
	Owner     projectfiles.ReleaseOwner `json:"owner"`
	ReaderSID string                    `json:"readerSid"`
}
type WindowsReceipt struct {
	Binding        WindowsBinding       `json:"binding"`
	Source         projectfiles.Receipt `json:"source"`
	ManifestSHA256 string               `json:"manifestSha256"`
}
type windowsManifest struct {
	Version int                   `json:"version"`
	Binding WindowsBinding        `json:"binding"`
	Source  projectfiles.Receipt  `json:"source"`
	Files   projectfiles.Manifest `json:"files"`
}

func (b WindowsBinding) Validate() error {
	if !validID(b.Owner.ProjectID) || !validID(b.Owner.UnitID) {
		return ErrInvalid
	}
	p := strings.Split(b.ReaderSID, "-")
	if len(p) != 9 || p[0] != "S" || p[1] != "1" || p[2] != "5" || p[3] != "80" && p[3] != "82" {
		return ErrInvalid
	}
	nonzero := false
	for _, v := range p[4:] {
		n, e := strconv.ParseUint(v, 10, 32)
		if e != nil || strconv.FormatUint(n, 10) != v {
			return ErrInvalid
		}
		nonzero = nonzero || n != 0
	}
	if !nonzero {
		return ErrInvalid
	}
	return nil
}
func (b WindowsBinding) Directory() string { return "unit-" + b.Owner.UnitID }
func (r WindowsReceipt) Directory() string { return "release-" + r.Source.AttemptID }
func (r WindowsReceipt) Payload() string   { return r.Directory() + `\payload` }
func (r WindowsReceipt) valid() bool {
	return r.Binding.Validate() == nil && validSource(r.Source) && hashPattern.MatchString(r.ManifestSHA256)
}
