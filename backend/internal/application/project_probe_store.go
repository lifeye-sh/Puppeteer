package application

import (
	"context"
	"errors"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

// Shared composition for HTTP probes and supervised expiry maintenance.
// Dispatch remains explicit and synchronous; there is no automatic retry worker.
func (a *App) projectProbeStore() *projectrelease.ProbeStore {
	return a.projectProbeStoreWithAudit("", "internal")
}

func (a *App) projectProbeStoreWithAudit(request, ip string) *projectrelease.ProbeStore {
	return projectrelease.NewProbeStore(a.db, func(ctx context.Context, event projectrelease.ProbeAudit) error {
		return a.audit.Detail(ctx, event.ActorID, event.Action, request, ip, map[string]string{
			"projectId": event.ProjectID, "runId": event.RunID, "stepId": event.StepID,
			"fromState": event.FromState, "toState": event.ToState,
		})
	})
}

func (a *App) projectProbeAuthorization(ip string) projectrelease.ProbeAuthorize {
	return func(ctx context.Context, actor, asset string) error {
		subject, err := a.identity.Subject(ctx, actor)
		if err != nil {
			return err
		}
		if !subject.Enabled {
			return fault.Denied
		}
		if err = a.allowed(ctx, &subject.User, "project.manage"); err != nil {
			return err
		}
		_, err = a.projectTargetAsset(ctx, &subject.User, asset, ip)
		return err
	}
}

// Internal callers use the same permission/audit composition as the HTTP route.
func (a *App) bindAgentProbe(ctx context.Context, actor, agentID, assetID string, version int64, ip string) error {
	err := a.db.Within(ctx, func(c context.Context) error {
		return a.bindAgentProbeTx(c, actor, agentID, assetID, version, 0, ip, "")
	})
	if err == nil {
		a.connectivity.DisconnectAgent(agentID)
	}
	return err
}

func (a *App) bindAgentProbeTx(ctx context.Context, actor, agentID, assetID string, version, assetVersion int64, ip, request string) error {
	subject, err := a.identity.Subject(ctx, actor)
	if err != nil {
		return err
	}
	if !subject.Enabled {
		return fault.Denied
	}
	if err = a.allowed(ctx, &subject.User, "identity.manage"); err != nil {
		return err
	}
	if assetID != "" {
		asset, e := a.projectTargetAsset(ctx, &subject.User, assetID, ip)
		if e != nil {
			return e
		}
		if assetVersion != 0 && assetVersion != asset.Version {
			return fault.Conflict
		}
		assetVersion = asset.Version
	}
	if err = a.connectivity.BindProbeAsset(ctx, agentID, assetID, version, assetVersion); err != nil {
		return err
	}
	return a.audit.Detail(ctx, actor, "agent.probe.binding.changed", request, ip, map[string]string{"agentId": agentID})
}

// runProjectProbe is an internal, synchronous adapter. Begin commits before any
// network send; all post-dispatch errors preserve an unknown conflict reservation.
func (a *App) runProjectProbe(ctx context.Context, actor, projectID, id, ip string) error {
	s := a.projectProbeStore()
	authorize := a.projectProbeAuthorization(ip)
	r, err := s.Get(ctx, actor, projectID, id, authorize)
	if err != nil {
		return err
	}
	if r.ActorID != actor {
		return fault.Denied
	}
	if r.State != projectrunner.Queued {
		return fault.Conflict
	}
	target, err := a.connectivity.ResolveAgentProbe(ctx, r.AssetID)
	if err != nil {
		return err
	}
	d, err := s.Begin(ctx, actor, projectID, id, target.Capability, authorize)
	if err != nil {
		return err
	}
	guard := func(c context.Context) error {
		// Get rechecks project membership as well as the current asset authorization.
		_, e := s.Get(c, actor, projectID, id, authorize)
		return e
	}
	raw, err := a.connectivity.ProbeHost(ctx, target, d.Request, guard)
	if err == nil {
		err = s.Complete(ctx, projectID, id, d.ClaimToken, raw, target.Capability, func(c context.Context, actor, asset string) error {
			if e := a.connectivity.CheckAgentProbe(c, target); e != nil {
				return e
			}
			return authorize(c, actor, asset)
		})
	}
	if err != nil {
		cleanup, done := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer done()
		return errors.Join(err, s.Interrupt(cleanup, projectID, id, d.ClaimToken))
	}
	return nil
}
