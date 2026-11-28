// Package projectcompose renders a bounded, immutable-image Compose application.
// It does not accept raw Compose YAML, host paths, Docker sockets or build steps.
package projectcompose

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

var ErrInvalid = errors.New("invalid managed Compose definition")

type Config struct {
	Services []Service `json:"services"`
}
type Service struct {
	Name       string   `json:"name"`
	Image      string   `json:"image"`
	Command    []string `json:"command"`
	UID        uint32   `json:"uid"`
	GID        uint32   `json:"gid"`
	MemoryMiB  int      `json:"memoryMiB"`
	CPUPercent int      `json:"cpuPercent"`
	PIDs       int      `json:"pids"`
	Restart    string   `json:"restart"`
	Ports      []Port   `json:"ports"`
}
type Port struct {
	HostIP    string `json:"hostIP"`
	Published int    `json:"published"`
	Target    int    `json:"target"`
	Protocol  string `json:"protocol"`
}
type Identity struct {
	ProjectID string `json:"projectId"`
	UnitID    string `json:"unitId"`
}
type Definition struct {
	Identity    Identity
	ProjectName string
	SHA256      string
	LabelSHA256 string
	Content     []byte
}

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
var repositoryPart = regexp.MustCompile(`^[a-z0-9]+(?:[._-][a-z0-9]+)*$`)
var registryPattern = regexp.MustCompile(`^[a-z0-9]+(?:[.-][a-z0-9]+)*(?::[0-9]{1,5})?$`)

func validID(s string) bool {
	return uuidPattern.MatchString(s) && s != "00000000-0000-0000-0000-000000000000"
}

// Fully qualified registry/repository@sha256 only; no implicit registry, tags,
// credentials, URL schemes or environment substitutions.
func ValidImage(s string) bool {
	if len(s) > 512 {
		return false
	}
	repository, hash, ok := strings.Cut(s, "@sha256:")
	if !ok || !digestPattern.MatchString(hash) {
		return false
	}
	parts := strings.Split(repository, "/")
	if len(parts) < 2 || !registryPattern.MatchString(parts[0]) {
		return false
	}
	if !strings.ContainsAny(parts[0], ".:") && parts[0] != "localhost" {
		return false
	}
	if _, port, hasPort := strings.Cut(parts[0], ":"); hasPort {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return false
		}
	}
	for _, part := range parts[1:] {
		if !repositoryPart.MatchString(part) {
			return false
		}
	}
	return true
}

func Validate(c Config) error {
	if len(c.Services) < 1 || len(c.Services) > 16 {
		return ErrInvalid
	}
	names := map[string]bool{}
	var sockets []Port
	total := 0
	for _, s := range c.Services {
		if !namePattern.MatchString(s.Name) || names[s.Name] || !ValidImage(s.Image) || s.UID == 0 || s.GID == 0 || s.UID >= 1<<31 || s.GID >= 1<<31 || s.MemoryMiB < 16 || s.MemoryMiB > 1048576 || s.CPUPercent < 1 || s.CPUPercent > 6400 || s.PIDs < 1 || s.PIDs > 4096 || len(s.Command) > 64 || len(s.Ports) > 16 {
			return ErrInvalid
		}
		names[s.Name] = true
		if s.Restart != "no" && s.Restart != "on-failure" && s.Restart != "always" && s.Restart != "unless-stopped" {
			return ErrInvalid
		}
		for _, arg := range s.Command {
			total += len(arg)
			if len(arg) > 2048 || !utf8.ValidString(arg) || strings.IndexFunc(arg, unicode.IsControl) >= 0 {
				return ErrInvalid
			}
		}
		if len(s.Command) > 0 && s.Command[0] == "" {
			return ErrInvalid
		}
		for _, p := range s.Ports {
			ip, err := netip.ParseAddr(p.HostIP)
			// IPv4-only avoids dual-stack wildcard ambiguity in initial ownership checks.
			if err != nil || !ip.Is4() || ip.String() != p.HostIP || ip.IsMulticast() || p.Published < 1 || p.Published > 65535 || p.Target < 1 || p.Target > 65535 || p.Protocol != "tcp" && p.Protocol != "udp" {
				return ErrInvalid
			}
			for _, old := range sockets {
				if p.Published == old.Published && p.Protocol == old.Protocol && (p.HostIP == old.HostIP || p.HostIP == "0.0.0.0" || old.HostIP == "0.0.0.0") {
					return ErrInvalid
				}
			}
			sockets = append(sockets, p)
		}
	}
	if total > 65536 {
		return ErrInvalid
	}
	return nil
}

func Render(id Identity, architecture string, c Config) (Definition, error) {
	if !validID(id.ProjectID) || !validID(id.UnitID) || architecture != "amd64" && architecture != "arm64" || Validate(c) != nil {
		return Definition{}, ErrInvalid
	}
	project := "nt-pdr-" + id.UnitID
	// Labels bind every resource to the typed configuration before rendering.
	raw, _ := json.Marshal(struct {
		Identity     Identity
		Architecture string
		Config       Config
	}{id, architecture, c})
	sum := sha256.Sum256(raw)
	configHash := hex.EncodeToString(sum[:])
	labels := map[string]string{"io.next-terminal.project": id.ProjectID, "io.next-terminal.unit": id.UnitID, "io.next-terminal.definition": configHash}
	services := map[string]any{}
	for _, s := range c.Services {
		ports := []map[string]any{}
		for _, p := range s.Ports {
			ports = append(ports, map[string]any{"host_ip": p.HostIP, "published": strconv.Itoa(p.Published), "target": p.Target, "protocol": p.Protocol})
		}
		service := map[string]any{
			"image": s.Image, "platform": "linux/" + architecture, "user": fmtUser(s.UID, s.GID),
			"read_only": true, "cap_drop": []string{"ALL"}, "security_opt": []string{"no-new-privileges:true"},
			"init": true, "mem_limit": int64(s.MemoryMiB) << 20, "cpus": float64(s.CPUPercent) / 100, "pids_limit": s.PIDs,
			"restart": s.Restart, "ports": ports, "labels": labels, "stop_grace_period": "30s",
			"tmpfs":   []string{"/tmp:rw,noexec,nosuid,nodev,size=67108864,mode=1777"},
			"logging": map[string]any{"driver": "json-file", "options": map[string]string{"max-size": "10m", "max-file": "2"}},
		}
		if len(s.Command) > 0 {
			args := make([]string, len(s.Command))
			for i, arg := range s.Command {
				args[i] = strings.ReplaceAll(arg, "$", "$$")
			}
			service["command"] = args
		}
		services[s.Name] = service
	}
	content, err := json.Marshal(struct {
		Name     string         `json:"name"`
		Services map[string]any `json:"services"`
		Networks map[string]any `json:"networks"`
	}{
		project, services, map[string]any{"default": map[string]any{"labels": map[string]string{"io.next-terminal.project": id.ProjectID, "io.next-terminal.unit": id.UnitID}}},
	})
	if err != nil {
		return Definition{}, err
	}
	sum = sha256.Sum256(content)
	return Definition{Identity: id, ProjectName: project, SHA256: hex.EncodeToString(sum[:]), LabelSHA256: configHash, Content: content}, nil
}

func fmtUser(uid, gid uint32) string {
	return strconv.FormatUint(uint64(uid), 10) + ":" + strconv.FormatUint(uint64(gid), 10)
}
