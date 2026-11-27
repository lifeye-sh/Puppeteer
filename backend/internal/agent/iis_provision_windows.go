//go:build windows

package agent

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectiisjob"
	"puppeteer/backend/internal/platform/winprivate"
)

func ProvisionIISUnits(ctx context.Context, c Config) error {
	if err := c.ValidateDeploymentUnits(); err != nil {
		return err
	}
	for _, u := range c.FileUnits {
		if u.IIS == nil {
			return errors.New("invalid IIS configuration")
		}
		if err := (winprivate.MachineStore{}).CreateDirectory(u.Root); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		if err := winprivate.CreatePublicationRoot(u.IIS.Site.PhysicalPath); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		root, e := os.OpenRoot(u.Root)
		if e != nil {
			return e
		}
		owner := projectfilejob.Owner{ProjectID: u.ProjectID, UnitID: u.UnitID, TargetID: c.ProbeAssetID, RunnerID: c.AgentID}
		e = projectiisjob.Check(ctx, root, owner, *u.IIS, true)
		if err := errors.Join(e, root.Close()); err != nil {
			return err
		}
	}
	return nil
}
