//go:build windows

package projectwrapper

import (
	"path/filepath"
	"puppeteer/backend/internal/platform/projectscm"
)

// Definition describes the initial manual-start service. A deployment must
// separately confirm application health before applying its boot policy.
func (c Config) Definition(wrapperExecutable, configPath, account string) (projectscm.Definition, error) {
	_, hash, e := c.Encode()
	if e != nil {
		return projectscm.Definition{}, e
	}
	if filepath.Base(configPath) != "wrapper-"+c.Publication.Source.AttemptID+".json" || filepath.Base(filepath.Dir(configPath)) != c.Binding.Directory() {
		return projectscm.Definition{}, ErrInvalid
	}
	return projectscm.Render(projectscm.Spec{Identity: projectscm.Identity{ProjectID: c.Binding.Owner.ProjectID, UnitID: c.Binding.Owner.UnitID, Name: c.Name}, DisplayName: "Next Terminal " + c.Name, Executable: wrapperExecutable, Arguments: []string{"--service", c.ServiceName(), "--config", configPath, "--config-sha256", hash}, Account: account, StartMode: "manual", StartTimeoutSeconds: 30, StopTimeoutSeconds: 10})
}
