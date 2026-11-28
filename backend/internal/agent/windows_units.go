package agent

import (
	"context"
	"errors"
	"os"
	"puppeteer/backend/internal/platform/artifactzip"
	"puppeteer/backend/internal/platform/projectwindowsjob"
	"runtime"
	"strings"
)

// Private roots, service identities and public roots are local operator opt-ins.
// A remote request can never add or initialize a deployment unit.
type WindowsServiceUnit struct {
	AllowServiceExecution bool                    `json:"allowServiceExecution,omitempty"`
	Root                  string                  `json:"root"`
	Scope                 projectwindowsjob.Scope `json:"scope"`
}

func (c Config) validateWindowsServiceUnits() error {
	return c.validateWindowsServiceUnitsFor(runtime.GOOS)
}
func (c Config) validateWindowsServiceUnitsFor(platform string) error {
	if len(c.WindowsServiceUnits) == 0 {
		return nil
	}
	if platform != "windows" || !validProbeAsset(c.ProbeAssetID) || !validProbeAsset(c.AgentID) || len(c.WindowsServiceUnits) > 16 || len(c.ServiceUnits) != 0 {
		return errors.New("Windows deployment requires exclusively bound Windows units")
	}
	units := map[string]bool{}
	roots := []string{}
	for _, file := range c.FileUnits {
		if file.IIS == nil {
			return errors.New("only IIS file units may share a Windows agent")
		}
		units[file.UnitID] = true
		roots = append(roots, file.Root, file.IIS.Site.PhysicalPath)
	}
	overlaps := func(a, b string) bool {
		a, b = strings.ToLower(a), strings.ToLower(b)
		return a == b || strings.HasPrefix(a, b+`\`) || strings.HasPrefix(b, a+`\`)
	}
	for _, u := range c.WindowsServiceUnits {
		s, root := u.Scope, u.Root
		if s.EnvironmentOnly() && u.AllowServiceExecution {
			return errors.New("Windows runtime preparation cannot enable service execution")
		}
		if s.Validate() != nil || strings.Contains(s.PublicationRoot, "/") || s.Owner.TargetID != c.ProbeAssetID || s.Owner.RunnerID != c.AgentID || units[s.Owner.UnitID] || len(root) < 4 || len(root) > 160 || root[0] < 'A' || root[0] > 'Z' || root[1:3] != `:\` || strings.Contains(root, "/") || !artifactzip.PortableName(strings.ReplaceAll(root[3:], `\`, "/")) || overlaps(root, s.PublicationRoot) {
			return errors.New("invalid Windows deployment unit")
		}
		for _, old := range roots {
			if overlaps(root, old) || overlaps(s.PublicationRoot, old) {
				return errors.New("overlapping Windows deployment roots")
			}
		}
		units[s.Owner.UnitID] = true
		roots = append(roots, root, s.PublicationRoot)
	}
	return nil
}

// ValidateDeploymentUnits performs configuration-only validation, before any
// connection or local initialization. Filesystem ACL checks remain mandatory.
func (c Config) ValidateDeploymentUnits() error {
	if _, err := c.containerScopes(); err != nil {
		return err
	}
	if err:=c.validateHostPreparations();err!=nil{return err}
	if err := c.validateFileUnits(); err != nil {
		return err
	}
	if err := c.validateServiceUnits(); err != nil {
		return err
	}
	return c.validateWindowsServiceUnits()
}

// InitWindowsServiceUnits initializes journals in already provisioned private
// NTFS roots. It neither creates directories nor installs SCM services.
func InitWindowsServiceUnits(ctx context.Context, c Config) error {
	if err := c.ValidateDeploymentUnits(); err != nil {
		return err
	}
	if len(c.WindowsServiceUnits) == 0 {
		return errors.New("no Windows deployment units configured")
	}
	return c.visitWindowsServiceRoots(ctx, true)
}
func (c Config) visitWindowsServiceRoots(ctx context.Context, initialize bool) error {
	for _, u := range c.WindowsServiceUnits {
		if err := ctx.Err(); err != nil {
			return err
		}
		root, err := os.OpenRoot(u.Root)
		if err != nil {
			return err
		}
		if initialize {
			_, err = projectwindowsjob.Init(ctx, root, u.Scope)
		} else {
			_, err = projectwindowsjob.Inspect(ctx, root, u.Scope)
		}
		closeErr := root.Close()
		if err != nil || closeErr != nil {
			return errors.Join(err, closeErr)
		}
	}
	return nil
}
