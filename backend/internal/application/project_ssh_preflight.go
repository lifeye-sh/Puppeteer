package application

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/ssh"
	"puppeteer/backend/internal/modules/connectivity"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/modules/resource"
	"puppeteer/backend/internal/modules/vault"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectssh"
)

type projectSSHInput struct {
	AssetID  string `json:"assetId"`
	Snapshot string `json:"snapshotSha256"`
}
type projectSSHAccess struct {
	actor string
	asset resource.Asset
	trust connectivity.Trust
	plan  projectrelease.ReleasePlanDetail
}

func (a *App) sshPreflightAccess(c context.Context, r *http.Request, in projectSSHInput) (projectSSHAccess, error) {
	var out projectSSHAccess
	u, e := a.require(r.WithContext(c), "project.manage")
	if e != nil {
		return out, e
	}
	s := projectrelease.New(a.db)
	project := r.PathValue("id")
	plan, e := s.ReleasePlan(c, u.ID, project, r.PathValue("planId"))
	if e != nil {
		return out, e
	}
	if e = s.AuthorizeEnvironment(c, u.ID, project, plan.Snapshot.Unit.EnvironmentID, "deploy"); e != nil {
		return out, e
	}
	if plan.ConfigurationChanged || plan.SnapshotSHA256 != in.Snapshot {
		return out, fault.Conflict
	}
	if plan.Snapshot.Unit.TargetOS != "linux" || plan.Snapshot.Runtime == nil || plan.Snapshot.Runtime.Deployment == nil {
		return out, fault.Invalid
	}
	if !slices.ContainsFunc(plan.Snapshot.Targets, func(t projectrelease.PlanTarget) bool { return t.AssetID == in.AssetID }) {
		return out, fault.Denied
	}
	ip := sourceIP(r)
	asset, e := a.projectTargetAsset(c, u, in.AssetID, ip)
	if e != nil {
		return out, e
	}
	if asset.Protocol != "ssh" || asset.CredentialID == "" {
		return out, fault.Invalid
	}
	if e = a.enforcePolicy(c, u, in.AssetID, ip, "execute", projectssh.Command); e != nil {
		return out, e
	}
	trust, e := a.connectivity.Get(c, asset.ID)
	if errors.Is(e, pgx.ErrNoRows) || e == nil && (trust.Host != asset.Host || trust.Port != asset.Port) {
		return out, problem(409, "ssh_host_untrusted", "请先为该资产确认 SSH 主机密钥")
	}
	if e != nil {
		return out, e
	}
	return projectSSHAccess{u.ID, asset, trust, plan}, nil
}

func (a *App) projectSSHDialer(ctx context.Context, v projectSSHAccess, id string, guard func(context.Context) error) connectivity.Dialer {
	switch {
	case v.asset.AgentID != "":
		return func(c context.Context, h string, p int) (net.Conn, error) {
			return a.connectivity.DialAgent(ctx, c, v.asset.AgentID, id, h, p, guard)
		}
	case v.asset.JumpID != "":
		return a.jumpDialer(ctx, v.asset.JumpID, v.actor, id)
	case v.asset.GatewayGroupID != "":
		return a.groupDialer(ctx, v.asset.GatewayGroupID, v.actor, id, guard)
	case v.asset.ProxyID != "":
		return a.proxyDialer(ctx, v.asset.ProxyID, v.actor, id)
	default:
		return nil
	}
}

func (a *App) runSSHPreflight(w http.ResponseWriter, r *http.Request) error {
	var input projectSSHInput
	if err := decode(w, r, &input); err != nil {
		return err
	}
	if !projectrelease.ValidID(input.AssetID) {
		return fault.Invalid
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	release, ok := a.tryHeavy()
	if !ok {
		return problem(429, "preflight_busy", "主机预检并发已满，请稍后再试")
	}
	defer release()
	id := uuid.NewString()
	request := requestID(r)
	ip := sourceIP(r)
	var initial projectSSHAccess
	var credential vault.Credential
	var auth ssh.AuthMethod
	var q projectssh.Request
	detail := map[string]string{"projectId": r.PathValue("id"), "planId": r.PathValue("planId"), "assetId": input.AssetID, "queryId": id}
	err := a.db.Within(ctx, func(c context.Context) error {
		var e error
		initial, e = a.sshPreflightAccess(c, r, input)
		if e != nil {
			return e
		}
		snap := initial.plan.Snapshot
		var budget int64
		if e = a.db.Row(c, "SELECT size+expanded_size FROM release_artifacts WHERE id=$1 AND project_id=$2 AND sha256=$3", snap.Artifact.ArtifactID, snap.ProjectID, snap.Artifact.SHA256).Scan(&budget); e != nil {
			return e
		}
		now := time.Now().UTC()
		deadline, _ := ctx.Deadline()
		q = projectssh.Request{Protocol: projectssh.Protocol, QueryID: id, Snapshot: input.Snapshot, Directory: snap.Runtime.Deployment.Directory, Architecture: snap.Unit.TargetArch, RequiredBytes: budget, IssuedAt: now, Deadline: deadline.UTC()}
		if !q.Valid(now) {
			return fault.Invalid
		}
		if e = a.audit.Detail(c, initial.actor, "project.preflight.ssh.request", request, ip, detail); e != nil {
			return e
		}
		credential, auth, e = a.vault.ProjectSSHAuth(c, initial.asset.CredentialID, initial.actor, id)
		return e
	})
	if err != nil {
		return err
	}
	checkWithin := func(tx context.Context) error {
		v, e := a.sshPreflightAccess(tx, r, input)
		if e != nil {
			return e
		}
		if v.actor != initial.actor || v.asset.Version != initial.asset.Version || v.trust.Version != initial.trust.Version || v.trust.PublicKey != initial.trust.PublicKey {
			return fault.Denied
		}
		cred, e := a.vault.Get(tx, v.asset.CredentialID)
		if e != nil {
			return e
		}
		if cred.Version != credential.Version {
			return fault.Denied
		}
		return nil
	}
	check := func(c context.Context) error { return a.db.Within(c, checkWithin) }
	life, stop := a.guardedNetworkLife(ctx, check)
	defer stop()
	dc, end := context.WithTimeout(life, time.Duration(initial.asset.ConnectTimeout)*time.Second)
	client, e := connectivity.ConnectUsing(dc, initial.trust, credential.Username, auth, a.projectSSHDialer(life, initial, id, check))
	end()
	auth = nil
	if e != nil {
		return problem(502, "ssh_preflight_connection", "SSH 连接或主机密钥校验失败")
	}
	defer client.Close()
	closeOnCancel := context.AfterFunc(life, func() { _ = client.Close() })
	defer closeOnCancel()
	session, e := client.NewSession()
	if e != nil {
		return problem(502, "ssh_preflight_channel", "无法打开 SSH 预检通道")
	}
	defer session.Close()
	raw, e := json.Marshal(q)
	if e != nil {
		return e
	}
	output := &taskOutput{}
	session.Stdin = bytes.NewReader(raw)
	session.Stdout = output
	session.Stderr = io.Discard
	if e = check(life); e != nil {
		return e
	}
	if e = session.Run(projectssh.Command); e != nil {
		return problem(502, "ssh_preflight_helper", "远端 Linux 预检助手未能完成检查")
	}
	result, truncated := output.snapshot()
	var evidence projectssh.Evidence
	if truncated || len(result) > 4096 || projectrunner.DecodeBounded([]byte(result), &evidence) != nil || !evidence.Valid(q) || evidence.ObservedAt.After(time.Now().UTC()) {
		return problem(502, "ssh_preflight_evidence", "远端预检回执无效或已过期")
	}
	if e = a.db.Within(life, func(tx context.Context) error {
		if e := checkWithin(tx); e != nil {
			return e
		}
		return a.audit.Detail(tx, initial.actor, "project.preflight.ssh.observe", request, ip, detail)
	}); e != nil {
		return e
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"evidence": evidence, "requiredBytes": q.RequiredBytes, "architectureMatches": evidence.Architecture == q.Architecture, "diskSufficient": evidence.Directory == "present" && evidence.FreeBytes >= q.RequiredBytes})
	return nil
}
