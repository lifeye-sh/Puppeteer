package projectrelease

import (
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectcompose"
	"puppeteer/backend/internal/platform/projectiis"
)

// DeploymentConfig describes intent only. It grants no ownership of existing
// directories, accounts, services, pools, certificates or bindings on a host.
type DeploymentConfig struct {
	Directory      string                 `json:"directory"`
	RetainVersions int                    `json:"retainVersions"`
	Systemd        *SystemdConfig         `json:"systemd,omitempty"`
	WindowsService *WindowsServiceConfig  `json:"windowsService,omitempty"`
	IIS            *IISConfig             `json:"iis,omitempty"`
	Compose        *projectcompose.Config `json:"compose,omitempty"`
}
type SystemdConfig struct {
	EnvironmentOnly bool   `json:"environmentOnly,omitempty"`
	PersistentData  bool   `json:"persistentData,omitempty"`
	Name            string `json:"name"`
	User            string `json:"user"`
	Group           string `json:"group"`
	Restart         string `json:"restart"`
	Enabled         bool   `json:"enabled"`
}
type WindowsServiceConfig struct {
	RuntimeConsumerUnit string `json:"runtimeConsumerUnit,omitempty"`
	RuntimeConsumerName string `json:"runtimeConsumerName,omitempty"`
	// Empty preserves the native-service meaning and digests of existing plans.
	Hosting      string `json:"hosting,omitempty"`
	MaxProcesses uint32 `json:"maxProcesses,omitempty"`
	Name         string `json:"name"`
	DisplayName  string `json:"displayName"`
	StartMode    string `json:"startMode"`
	Account      string `json:"account"`
}
type IISConfig struct {
	UpstreamPort          int          `json:"upstreamPort,omitempty"`
	SiteName              string       `json:"siteName"`
	ApplicationPool       string       `json:"applicationPool"`
	ManagedRuntimeVersion string       `json:"managedRuntimeVersion"`
	PipelineMode          string       `json:"pipelineMode"`
	Bindings              []IISBinding `json:"bindings"`
}
type IISBinding struct {
	Protocol              string `json:"protocol"`
	IPAddress             string `json:"ipAddress"`
	Port                  int    `json:"port"`
	Hostname              string `json:"hostname"`
	CertificateThumbprint string `json:"certificateThumbprint"`
	SNI                   bool   `json:"sni"`
}

// Deliberately narrower than native platform names; no shell or unit expansion.
var deploymentName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
var unixAccount = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
var dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
var certificateThumbprint = regexp.MustCompile(`^[0-9A-F]{40}$`)

func validBindingHostname(host string) bool {
	if host == "" {
		return true
	}
	if len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func ValidateDeployment(unit Unit, d *DeploymentConfig) error {
	if d == nil || !validTargetPath(d.Directory, unit.TargetOS) || d.RetainVersions < 1 || d.RetainVersions > 20 {
		return fault.Invalid
	}
	if d.Compose != nil && unit.Mode != "docker-compose" {
		return fault.Invalid
	}
	// A release directory must be a child, not a drive/filesystem root. Avoid
	// alternate spellings here; real containment/ACL checks belong to the runner.
	path := d.Directory
	if unit.TargetOS == "windows" {
		path = strings.ReplaceAll(path[3:], `\`, "/")
		if strings.HasPrefix(path, "/") {
			return fault.Invalid
		}
	}
	if path == "" || path == "/" || strings.HasSuffix(path, "/") || strings.Contains(path, "//") {
		return fault.Invalid
	}
	switch unit.Mode {
	case "docker-compose":
		if unit.TargetOS != "linux" || d.Compose == nil || d.Systemd != nil || d.WindowsService != nil || d.IIS != nil || projectcompose.Validate(*d.Compose) != nil {
			return fault.Invalid
		}
	case "files":
		if d.Systemd != nil || d.WindowsService != nil || d.IIS != nil {
			return fault.Invalid
		}
	case "systemd":
		c := d.Systemd
		if unit.TargetOS != "linux" || c == nil || d.WindowsService != nil || d.IIS != nil || !deploymentName.MatchString(c.Name) || !unixAccount.MatchString(c.User) || c.User == "root" || c.Group == "root" || c.Group != "" && !unixAccount.MatchString(c.Group) || !contains([]string{"no", "on-failure", "always"}, c.Restart) {
			return fault.Invalid
		}
	case "windows-service":
		c := d.WindowsService
		if unit.TargetOS != "windows" || c == nil || d.Systemd != nil || d.IIS != nil || !deploymentName.MatchString(c.Name) || !utf8.ValidString(c.DisplayName) || utf8.RuneCountInString(c.DisplayName) < 1 || utf8.RuneCountInString(c.DisplayName) > 120 || strings.TrimSpace(c.DisplayName) != c.DisplayName || strings.IndexFunc(c.DisplayName, unicode.IsControl) >= 0 || !contains([]string{"automatic", "manual", "delayed-auto"}, c.StartMode) || !contains([]string{"LocalService", "NetworkService", "LocalSystem"}, c.Account) {
			return fault.Invalid
		}
		if !contains([]string{"", "native", "wrapper"}, c.Hosting) || c.Hosting != "wrapper" && c.MaxProcesses != 0 || c.Hosting == "wrapper" && (c.MaxProcesses < 1 || c.MaxProcesses > 128 || c.Account == "LocalSystem") {
			return fault.Invalid
		}
		if c.RuntimeConsumerUnit != "" {
			if !ValidID(c.RuntimeConsumerUnit) || c.RuntimeConsumerUnit == unit.ID || !deploymentName.MatchString(c.RuntimeConsumerName) || c.Hosting != "native" {
				return fault.Invalid
			}
		} else if c.RuntimeConsumerName != "" {
			return fault.Invalid
		}
	case "iis-static", "iis-aspnet", "iis-proxy":
		c := d.IIS
		if unit.TargetOS != "windows" || c == nil || d.Systemd != nil || d.WindowsService != nil || !deploymentName.MatchString(c.SiteName) || !deploymentName.MatchString(c.ApplicationPool) || !contains([]string{"none", "v4.0"}, c.ManagedRuntimeVersion) || !contains([]string{"Integrated", "Classic"}, c.PipelineMode) || len(c.Bindings) < 1 || len(c.Bindings) > 16 {
			return fault.Invalid
		}
		if (unit.Mode == "iis-proxy") != (c.UpstreamPort != 0) || c.UpstreamPort != 0 && (c.UpstreamPort < 1024 || c.UpstreamPort > 65535) {
			return fault.Invalid
		}
		if unit.Mode != "iis-aspnet" && c.ManagedRuntimeVersion != "none" || c.ManagedRuntimeVersion == "none" && c.PipelineMode != "Integrated" {
			return fault.Invalid
		}
		seen := map[string]bool{}
		for n, b := range c.Bindings {
			if b.Port == c.UpstreamPort {
				return fault.Invalid
			}
			current := projectiis.Binding{Protocol: b.Protocol, IPAddress: b.IPAddress, Port: b.Port, Hostname: b.Hostname, CertificateThumbprint: b.CertificateThumbprint, SNI: b.SNI}
			for _, prior := range c.Bindings[:n] {
				old := projectiis.Binding{Protocol: prior.Protocol, IPAddress: prior.IPAddress, Port: prior.Port, Hostname: prior.Hostname, CertificateThumbprint: prior.CertificateThumbprint, SNI: prior.SNI}
				if projectiis.Overlaps(current, old) {
					return fault.Invalid
				}
			}
			if b.Protocol != "http" && b.Protocol != "https" || b.Port < 1 || b.Port > 65535 || !validBindingHostname(b.Hostname) {
				return fault.Invalid
			}
			if b.IPAddress != "*" {
				ip, err := netip.ParseAddr(b.IPAddress)
				if err != nil || ip.Zone() != "" || ip.Is4In6() || ip.String() != b.IPAddress {
					return fault.Invalid
				}
			}
			if b.Protocol == "http" {
				if b.SNI || b.CertificateThumbprint != "" {
					return fault.Invalid
				}
			} else if !certificateThumbprint.MatchString(b.CertificateThumbprint) || b.SNI && (b.Hostname == "" || isIPAddress(b.Hostname)) {
				return fault.Invalid
			}
			// Remote inventory must additionally exclude collisions with other sites.
			key := b.Protocol + "|" + strconv.Itoa(b.Port) + "|" + b.IPAddress + "|" + b.Hostname
			if seen[key] {
				return fault.Invalid
			}
			seen[key] = true
		}
	default:
		return fault.Invalid
	}
	return nil
}

func isIPAddress(value string) bool { _, err := netip.ParseAddr(value); return err == nil }
