package projectrelease

import (
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectiis"
	"puppeteer/backend/internal/platform/projectrunner"
)

func iisMode(mode string) bool {
	return mode == "iis-static" || mode == "iis-aspnet" || mode == "iis-proxy"
}

func iisBinding(s PlanSnapshot) (*projectrunner.IISBinding, error) {
	if !iisMode(s.Unit.Mode) || s.Runtime == nil || s.Runtime.Deployment == nil || s.Runtime.Deployment.IIS == nil || len(s.Variables) != 0 {
		return nil, fault.Conflict
	}
	d := s.Runtime.Deployment
	c := d.IIS
	site := projectiis.Spec{Identity: projectiis.Identity{ProjectID: s.ProjectID, UnitID: s.Unit.ID, SiteName: c.SiteName, PoolName: c.ApplicationPool}, PhysicalPath: d.Directory, ManagedRuntimeVersion: c.ManagedRuntimeVersion, PipelineMode: c.PipelineMode}
	for _, b := range c.Bindings {
		site.Bindings = append(site.Bindings, projectiis.Binding(b))
	}
	site.UpstreamPort = c.UpstreamPort
	scope := projectiis.Scope{Mode: s.Unit.Mode, Site: site}
	hash, e := scope.Digest()
	health := windowsPlanHealth(s.Runtime.Health)
	if _, err := scope.HealthHost(health); e != nil || err != nil {
		return nil, fault.Conflict
	}
	return &projectrunner.IISBinding{ScopeSHA256: hash, Health: health}, nil
}
