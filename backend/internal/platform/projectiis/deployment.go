package projectiis

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"puppeteer/backend/internal/platform/projectprocess"
)

// Scope is configured locally by the operator. PhysicalPath is the publication
// parent; each site's actual path is constructed from a verified receipt.
type Scope struct {
	Mode string `json:"mode"`
	Site Spec   `json:"site"`
	// Local operator opt-in for a preconfigured, stopped bootstrap site.
	// The control plane cannot request adoption or change its definition.
	AdoptExisting bool `json:"adoptExisting,omitempty"`
}

func (s Scope) Digest() (string, error) {
	d, err := Render(s.Site)
	if err != nil || s.Mode != "iis-static" && s.Mode != "iis-aspnet" && s.Mode != "iis-proxy" || (s.Mode == "iis-proxy") != (s.Site.UpstreamPort != 0) || s.Mode == "iis-static" && s.Site.ManagedRuntimeVersion != "none" {
		return "", ErrInvalid
	}
	sum := sha256.Sum256([]byte(s.Mode + "\n" + d.SHA256))
	return hex.EncodeToString(sum[:]), nil
}

func (s Scope) HealthHost(h projectprocess.Health) (string, error) {
	if h.Kind != "http" || h.Validate() != nil {
		return "", ErrInvalid
	}
	for _, b := range s.Site.Bindings {
		if (b.IPAddress == "*" || b.IPAddress == "0.0.0.0" || b.IPAddress == "127.0.0.1") && b.Port == h.Port && (b.Protocol == "https") == h.TLS {
			return b.Hostname, nil
		}
	}
	return "", ErrConflict
}

// Two scopes on an Agent must never authorize the same protected tree.
func IndependentRoots(a, b string) bool {
	if !validPath(a) || !validPath(b) {
		return false
	}
	a, b = strings.ToLower(a), strings.ToLower(b)
	return a != b && !strings.HasPrefix(a, b+`\`) && !strings.HasPrefix(b, a+`\`)
}
