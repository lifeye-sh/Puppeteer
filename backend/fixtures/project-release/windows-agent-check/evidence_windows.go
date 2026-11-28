//go:build windows

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
	"puppeteer/backend/internal/platform/winprivate"
)

func noAgentService() error {
	m, e := mgr.Connect()
	if e != nil {
		return e
	}
	defer m.Disconnect()
	h, e := m.OpenService("NextTerminalAgent")
	if e == nil {
		h.Close()
		return errors.New("Agent service exists; fixture evidence left untouched")
	}
	if !errors.Is(e, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return e
	}
	return nil
}
func machineTree(dir string) (*winprivate.MachineTree, error) {
	r, e := os.OpenRoot(dir)
	if e != nil {
		return nil, e
	}
	defer r.Close()
	return winprivate.OpenMachineTree(r)
}

// Archive only this fixture's five machine-private files. An open handle on
// the recently unloaded executable can transiently prevent a directory move.
// Copies are verified (including after a partial prior archive) before removing
// individually identified files. Unknown children are never removed.
func archiveAgentEvidence(id, inputs, hash string) error {
	if e := winprivate.RequireLocalSystem(); e != nil {
		return e
	}
	device, e := uuid.Parse(id)
	if e != nil || device == uuid.Nil || device.String() != id || len(hash) != 64 {
		return errors.New("invalid fixture device or SHA256")
	}
	windir, e := windows.GetWindowsDirectory()
	if e != nil {
		return e
	}
	volume := filepath.VolumeName(windir)
	root := volume + `\NT-PDR-Agent`
	suffix := strings.TrimPrefix(filepath.Base(inputs), "NT-PDR-agent-cli-")
	suffixID, e := uuid.Parse(suffix)
	if e != nil || suffixID.String() != suffix || inputs != volume+`\NT-PDR-agent-cli-`+suffix {
		return errors.New("unrecognized fixture evidence directory")
	}
	if e = noAgentService(); e != nil {
		return e
	}
	dstParent, e := machineTree(inputs)
	if e != nil {
		return e
	}
	defer dstParent.Close()
	ca, e := dstParent.ReadFile("accept-ca.pem", 12<<10)
	if e != nil {
		return e
	}
	dst, e := dstParent.OpenDirectory("installed-agent")
	if errors.Is(e, os.ErrNotExist) {
		dst, e = dstParent.CreateDirectory("installed-agent")
	}
	if e != nil {
		return e
	}
	defer dst.Close()
	src, e := machineTree(root)
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	if src != nil {
		defer func() {
			if src != nil {
				src.Close()
			}
		}()
	}
	const configLimit = 16 << 10
	files := []string{"nt-agent.exe", "installer.lock", "enrollment.json", "installation.json", "agent.json"}
	allowed := map[string]bool{}
	for _, name := range files {
		allowed[name] = true
	}
	for _, t := range []*winprivate.MachineTree{src, dst} {
		if t == nil {
			continue
		}
		names, e := t.Names(10)
		if e != nil {
			return e
		}
		for _, n := range names {
			if !allowed[n] {
				return fmt.Errorf("unrecognized fixture content %q", n)
			}
		}
	}
	contents := map[string][]byte{}
	defer func() {
		for _, v := range contents {
			clear(v)
		}
	}()
	for _, name := range files {
		limit := int64(configLimit)
		if name == "nt-agent.exe" {
			limit = winprivate.MaxTreeFileBytes
		}
		archived, ae := dst.ReadFile(name, limit)
		if ae != nil && !errors.Is(ae, os.ErrNotExist) {
			return ae
		}
		var current []byte
		se := error(os.ErrNotExist)
		if src != nil {
			current, se = src.ReadFile(name, limit)
		}
		if se != nil && !errors.Is(se, os.ErrNotExist) {
			return se
		}
		if ae != nil && se != nil {
			return fmt.Errorf("missing evidence file %s", name)
		}
		if ae == nil && se == nil && !bytes.Equal(archived, current) {
			clear(current)
			clear(archived)
			return errors.New("live and archived fixture bytes differ")
		}
		if se == nil {
			contents[name] = current
			clear(archived)
		} else {
			contents[name] = archived
		}
	}
	var install struct {
		AgentID string `json:"agentId"`
		Root    string `json:"root"`
		SHA     string `json:"sha256"`
	}
	var cfg struct {
		AgentID  string `json:"agentId"`
		Endpoint string `json:"endpoint"`
		CA       string `json:"windowsServiceCaPem"`
	}
	var enrollment struct{ Endpoint, Name string }
	if json.Unmarshal(contents["installation.json"], &install) != nil || json.Unmarshal(contents["agent.json"], &cfg) != nil || json.Unmarshal(contents["enrollment.json"], &enrollment) != nil {
		return errors.New("invalid fixture identity evidence")
	}
	sum := sha256.Sum256(contents["nt-agent.exe"])
	u, e := url.Parse(cfg.Endpoint)
	if e != nil || u.Scheme != "https" || !net.ParseIP(u.Hostname()).IsLoopback() || enrollment.Endpoint != cfg.Endpoint || enrollment.Name != "work-isolated-acceptance" || cfg.CA != string(ca) || cfg.AgentID != id || install.AgentID != id || install.Root != root || !strings.EqualFold(install.SHA, hash) || !strings.EqualFold(hex.EncodeToString(sum[:]), hash) {
		return errors.New("fixed root is not the requested test enrollment and binary")
	}
	for _, name := range files {
		content := contents[name]
		existing, e := dst.ReadFile(name, winprivate.MaxTreeFileBytes)
		if errors.Is(e, os.ErrNotExist) {
			if e = dst.CreateFile(name, content); e != nil {
				return e
			}
			existing, e = dst.ReadFile(name, winprivate.MaxTreeFileBytes)
		}
		matches := bytes.Equal(existing, content)
		clear(existing)
		if e != nil || !matches {
			return errors.New("failed to verify archived fixture copy")
		}
	}
	if e = dst.Sync(); e != nil {
		return e
	}
	if src == nil {
		return nil
	}
	if e = noAgentService(); e != nil {
		return e
	}
	for _, name := range files {
		raw, e := src.ReadFile(name, winprivate.MaxTreeFileBytes)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return e
		}
		same := bytes.Equal(raw, contents[name])
		clear(raw)
		if !same {
			return errors.New("fixture changed after verified copy")
		}
		until := time.Now().Add(20 * time.Second)
		for {
			e = src.RemoveFile(name)
			if e == nil {
				break
			}
			if !time.Now().Before(until) || (!errors.Is(e, windows.ERROR_SHARING_VIOLATION) && !errors.Is(e, windows.ERROR_ACCESS_DENIED)) {
				return fmt.Errorf("remove verified %s: %w", name, e)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	names, e := src.Names(10)
	if e != nil || len(names) != 0 {
		return errors.New("fixed root is not empty; retained")
	}
	if e = src.Close(); e != nil {
		return e
	}
	src = nil
	// RemoveDirectoryW refuses any nonempty or replaced file. The fixed parent
	// must still pass the installer's checked local NTFS owner/DACL policy.
	if e = (winprivate.MachineStore{}).CheckInstallParent(root); e != nil {
		return e
	}
	path, e := windows.UTF16PtrFromString(root)
	if e != nil {
		return e
	}
	until := time.Now().Add(5 * time.Second)
	for {
		e = windows.RemoveDirectory(path)
		if e == nil {
			return nil
		}
		if !errors.Is(e, windows.ERROR_ACCESS_DENIED) && !errors.Is(e, windows.ERROR_SHARING_VIOLATION) || !time.Now().Before(until) {
			return e
		}
		time.Sleep(200 * time.Millisecond)
	}
}
