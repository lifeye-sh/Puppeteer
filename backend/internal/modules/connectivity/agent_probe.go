package connectivity

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

// AgentProbeTarget is resolved from an explicit operator binding AND the live
// authenticated channel. assets.agent_id (a forwarding route) is never used.
type AgentProbeTarget struct {
	AgentID, AssetID                              string
	ConnectionEpoch, BindingVersion, AssetVersion int64
	Capability                                    projectrunner.Capability
}

func probeID(s string) bool {
	id, err := uuid.Parse(s)
	return err == nil && id != uuid.Nil && id.String() == s
}

// BindProbeAsset is an internal operator port. Caller must authenticate an
// administrator, verify asset/gateway management rights, and audit in this tx.
// A changed binding invalidates the existing connection epoch; reconnect needed.
func (s *Service) BindProbeAsset(ctx context.Context, agentID, assetID string, version, expectedAssetVersion int64) error {
	if !s.db.InTransaction(ctx) || !probeID(agentID) || version < 1 || (assetID != "" && !probeID(assetID)) {
		return fault.Invalid
	}
	var assetVersion any
	if assetID != "" {
		var v int64
		if err := s.db.Row(ctx, `SELECT version FROM resource_registry WHERE id=$1 AND kind='asset' AND enabled AND deleted_at IS NULL FOR SHARE`, assetID).Scan(&v); err != nil {
			return err
		}
		if v != expectedAssetVersion {
			return fault.Conflict
		}
		assetVersion = v
	}
	tag, err := s.db.Exec(ctx, `UPDATE agent_gateway_configs SET probe_asset_id=NULLIF($2,'')::uuid,probe_asset_version=$3,probe_binding_version=probe_binding_version+1,connection_epoch=connection_epoch+1 WHERE id=$1 AND probe_binding_version=$4 AND (revoked_at IS NULL OR $2='')`, agentID, assetID, assetVersion, version)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fault.Conflict
	}
	return nil
}

// Internal snapshot only; application must resolve current asset access before
// returning an asset identifier or any readiness information to a browser.
type AgentProbeBinding struct {
	AssetID               string
	Version, AssetVersion int64
	Revoked, Current      bool
	Platform              projectrunner.Platform
}

func (s *Service) AgentProbeBinding(ctx context.Context, agentID string) (AgentProbeBinding, error) {
	var out AgentProbeBinding
	if !probeID(agentID) {
		return out, fault.Invalid
	}
	err := s.db.Row(ctx, `SELECT COALESCE(g.probe_asset_id::text,''),g.probe_binding_version,COALESCE(g.probe_asset_version,0),g.revoked_at IS NOT NULL,COALESCE(r.enabled AND r.deleted_at IS NULL AND r.version=g.probe_asset_version,false),g.os,g.arch FROM agent_gateway_configs g LEFT JOIN resource_registry r ON r.id=g.probe_asset_id WHERE g.id=$1`, agentID).Scan(&out.AssetID, &out.Version, &out.AssetVersion, &out.Revoked, &out.Current, &out.Platform.OS, &out.Platform.Architecture)
	return out, err
}
func (s *Service) ResolveAgentProbe(ctx context.Context, assetID string) (AgentProbeTarget, error) {
	var out AgentProbeTarget
	if !probeID(assetID) {
		return out, fault.Invalid
	}
	err := s.db.Row(ctx, `SELECT g.id,g.connection_epoch,g.probe_binding_version,g.probe_asset_version,g.os,g.arch FROM agent_gateway_configs g JOIN resource_registry r ON r.id=g.probe_asset_id WHERE g.probe_asset_id=$1 AND g.revoked_at IS NULL AND r.enabled AND r.deleted_at IS NULL AND r.version=g.probe_asset_version`, assetID).Scan(&out.AgentID, &out.ConnectionEpoch, &out.BindingVersion, &out.AssetVersion, &out.Capability.Platform.OS, &out.Capability.Platform.Architecture)
	if err != nil {
		return AgentProbeTarget{}, err
	}
	out.AssetID = assetID
	out.Capability.Protocol = projectrunner.Protocol
	out.Capability.RunnerID = out.AgentID
	out.Capability.Operations = []string{projectrunner.ProbeHost}
	if err = s.CheckAgentProbe(ctx, out); err != nil {
		return AgentProbeTarget{}, err
	}
	return out, nil
}
func (s *Service) CheckAgentProbe(ctx context.Context, target AgentProbeTarget) error {
	s.agents.mu.Lock()
	ch := s.agents.active[target.AgentID]
	ok := ch != nil && ch.ready && ch.probe && ch.epoch == target.ConnectionEpoch && ch.probeAssetID == target.AssetID && ch.probePlatform == target.Capability.Platform && !ch.mux.IsClosed()
	keyHash := ""
	if ok {
		keyHash = ch.credentialHash
	}
	s.agents.mu.Unlock()
	if !ok {
		return ErrAgentOffline
	}
	var valid bool
	err := s.db.Row(ctx, `SELECT EXISTS(SELECT 1 FROM agent_gateway_configs g JOIN resource_registry r ON r.id=g.probe_asset_id WHERE g.id=$1 AND g.probe_asset_id=$2 AND g.connection_epoch=$3 AND g.probe_binding_version=$4 AND g.probe_asset_version=$5 AND g.revoked_at IS NULL AND r.enabled AND r.deleted_at IS NULL AND r.version=g.probe_asset_version AND (g.credential_hash=$6 OR (g.previous_credential_hash=$6 AND g.previous_expires_at>now())))`, target.AgentID, target.AssetID, target.ConnectionEpoch, target.BindingVersion, target.AssetVersion, keyHash).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return fault.Denied
	}
	return nil
}

// ProbeHost sends only the bounded read-only contract; no arbitrary command or
// target address crosses this channel. An error after Begin must be recorded as
// unknown by the run owner; this transport never retries or fabricates a result.
func (s *Service) ProbeHost(ctx context.Context, target AgentProbeTarget, q projectrunner.Request, authorize func(context.Context) error) ([]byte, error) {
	if authorize == nil || q.Binding.RunnerID != target.AgentID || q.Binding.TargetID != target.AssetID || q.Platform != target.Capability.Platform {
		return nil, fault.Denied
	}
	if err := q.Validate(); err != nil {
		return nil, err
	}
	if time.Now().Before(q.IssuedAt) || !time.Now().Before(q.Deadline) {
		return nil, projectrunner.ErrExpired
	}
	guard := func(c context.Context) error {
		if e := s.CheckAgentProbe(c, target); e != nil {
			return e
		}
		return authorize(c)
	}
	if err := guard(ctx); err != nil {
		return nil, err
	}
	s.agents.mu.Lock()
	ch := s.agents.active[target.AgentID]
	if ch == nil || ch.epoch != target.ConnectionEpoch {
		s.agents.mu.Unlock()
		return nil, ErrAgentOffline
	}
	s.agents.mu.Unlock()
	select {
	case ch.probeSlots <- struct{}{}:
		defer func() { <-ch.probeSlots }()
	default:
		return nil, fault.Conflict
	}
	life, cancel := context.WithDeadline(ctx, q.Deadline)
	defer cancel()
	stream, err := ch.mux.OpenStream()
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	stop := context.AfterFunc(life, func() { stream.Close() })
	defer stop()
	deadline := time.Now().Add(10 * time.Second)
	if q.Deadline.Before(deadline) {
		deadline = q.Deadline
	}
	_ = stream.SetDeadline(deadline)
	if err = guard(life); err != nil {
		return nil, err
	}
	guardDone := make(chan struct{})
	go func() {
		defer close(guardDone)
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-life.Done():
				return
			case <-ticker.C:
				c, done := context.WithTimeout(life, time.Second)
				e := guard(c)
				done()
				if e != nil {
					cancel()
					return
				}
			}
		}
	}()
	defer func() { cancel(); <-guardDone }()
	if err = projectrunner.WriteProbeFrame(stream, projectrunner.ProbeMessage{Type: projectrunner.ProbeStream, ConnectionEpoch: target.ConnectionEpoch, Request: q}); err != nil {
		return nil, err
	}
	raw, err := projectrunner.ReadProbeFrame(stream)
	if err != nil {
		return nil, err
	}
	rc, err := projectrunner.DecodeReceipt(raw, q)
	if err != nil {
		return nil, err
	}
	if err = guard(life); err != nil {
		return nil, err
	}
	if life.Err() != nil {
		return nil, life.Err()
	}
	return json.Marshal(rc)
}
