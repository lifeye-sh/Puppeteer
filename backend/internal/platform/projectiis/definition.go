// Package projectiis defines isolated IIS sites and application pools.
package projectiis

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var ErrInvalid = errors.New("invalid managed IIS definition")
var ErrConflict = errors.New("IIS resource or binding conflict")

type Identity struct{ ProjectID, UnitID, SiteName, PoolName string }
type Binding struct {
	Protocol              string `json:"protocol"`
	IPAddress             string `json:"ipAddress"`
	Port                  int    `json:"port"`
	Hostname              string `json:"hostname"`
	CertificateThumbprint string `json:"certificateThumbprint"`
	SNI                   bool   `json:"sni"`
}
type Spec struct {
	// Only proxy scopes register an HTTP listener on the local machine. Omission
	// preserves the definition digest for previously registered IIS sites.
	UpstreamPort          int `json:"upstreamPort,omitempty"`
	Identity              Identity
	PhysicalPath          string
	ManagedRuntimeVersion string
	PipelineMode          string
	Bindings              []Binding
}
type Definition struct {
	Spec     Spec
	SHA256   string
	SiteName string
	PoolName string
}

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var namePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
var hostLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
var thumbprint = regexp.MustCompile(`^[0-9A-F]{40}$`)
var deviceName = regexp.MustCompile(`^(CON|PRN|AUX|NUL|COM[1-9¹²³]|LPT[1-9¹²³])$`)

func validID(s string) bool {
	return uuidPattern.MatchString(s) && s != "00000000-0000-0000-0000-000000000000"
}
func validPath(p string) bool {
	if len(p) < 4 || len(p) > 2048 || p[0] < 'A' || p[0] > 'Z' || p[1:3] != `:\` || !utf8.ValidString(p) || strings.IndexFunc(p, unicode.IsControl) >= 0 || strings.ContainsAny(p[3:], `/:*?"<>|%`) {
		return false
	}
	for _, part := range strings.Split(p[3:], `\`) {
		if part == "" || part == "." || part == ".." || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || deviceName.MatchString(strings.ToUpper(strings.SplitN(part, ".", 2)[0])) {
			return false
		}
	}
	return true
}
func validHostname(s string) bool {
	if s == "" {
		return true
	}
	if len(s) > 253 {
		return false
	}
	for _, part := range strings.Split(s, ".") {
		if !hostLabel.MatchString(part) {
			return false
		}
	}
	return true
}
func ValidateBinding(b Binding) error {
	if b.Protocol != "http" && b.Protocol != "https" || b.Port < 1 || b.Port > 65535 || !validHostname(b.Hostname) {
		return ErrInvalid
	}
	if b.IPAddress != "*" {
		ip, err := netip.ParseAddr(b.IPAddress)
		if err != nil || ip.Zone() != "" || ip.Is4In6() || ip.String() != b.IPAddress {
			return ErrInvalid
		}
	}
	if b.Protocol == "http" {
		if b.CertificateThumbprint != "" || b.SNI {
			return ErrInvalid
		}
	} else {
		_, ipErr := netip.ParseAddr(b.Hostname)
		if !thumbprint.MatchString(b.CertificateThumbprint) || b.SNI && (b.Hostname == "" || ipErr == nil) {
			return ErrInvalid
		}
	}
	return nil
}

// Overlaps is deliberately conservative for wildcard host/IP bindings and
// non-SNI TLS endpoints; external sites must be checked before a write.
func Overlaps(a, b Binding) bool {
	if a.Protocol != b.Protocol || a.Port != b.Port {
		return false
	}
	wildcard := func(value string) bool {
		if value == "*" {
			return true
		}
		ip, err := netip.ParseAddr(value)
		return err == nil && ip.IsUnspecified()
	}
	if a.IPAddress != b.IPAddress && !wildcard(a.IPAddress) && !wildcard(b.IPAddress) {
		return false
	}
	return a.Hostname == b.Hostname || a.Hostname == "" || b.Hostname == "" || a.Protocol == "https" && (!a.SNI || !b.SNI)
}
func (b Binding) Information() string {
	ip := b.IPAddress
	if strings.Contains(ip, ":") {
		ip = "[" + ip + "]"
	}
	return ip + ":" + strconv.Itoa(b.Port) + ":" + b.Hostname
}
func Render(s Spec) (Definition, error) {
	i := s.Identity
	if !validID(i.ProjectID) || !validID(i.UnitID) || !namePattern.MatchString(i.SiteName) || !namePattern.MatchString(i.PoolName) || !validPath(s.PhysicalPath) ||
		s.ManagedRuntimeVersion != "none" && s.ManagedRuntimeVersion != "v4.0" ||
		s.PipelineMode != "Integrated" && s.PipelineMode != "Classic" ||
		s.ManagedRuntimeVersion == "none" && s.PipelineMode != "Integrated" || len(s.Bindings) < 1 || len(s.Bindings) > 16 {
		return Definition{}, ErrInvalid
	}
	for n, b := range s.Bindings {
		if s.UpstreamPort != 0 && (s.UpstreamPort < 1024 || s.UpstreamPort > 65535 || s.UpstreamPort == b.Port || s.ManagedRuntimeVersion != "none") {
			return Definition{}, ErrInvalid
		}
		if ValidateBinding(b) != nil {
			return Definition{}, ErrInvalid
		}
		for _, old := range s.Bindings[:n] {
			if Overlaps(old, b) {
				return Definition{}, ErrConflict
			}
		}
	}
	s.Bindings = append([]Binding{}, s.Bindings...)
	raw, _ := json.Marshal(s)
	hash := sha256.Sum256(raw)
	prefix := "nt-pdr-" + i.UnitID + "-"
	return Definition{s, hex.EncodeToString(hash[:]), prefix + i.SiteName, prefix + i.PoolName}, nil
}
