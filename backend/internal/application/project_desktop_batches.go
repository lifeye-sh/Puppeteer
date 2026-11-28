package application

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type desktopGroupInput struct {
	Name   string   `json:"name"`
	Assets []string `json:"assets"`
}
type desktopBatchPolicy struct {
	Gate            string `json:"gate"`
	Product         string `json:"product,omitempty"`
	ExpectedVersion string `json:"expectedVersion,omitempty"`
	Scope           string `json:"scope,omitempty"`
	Executable      string `json:"executableSha256,omitempty"`
}
type desktopBatchInput struct {
	Action   string              `json:"action"`
	Version  int64               `json:"version"`
	Snapshot string              `json:"snapshotSha256"`
	Review   string              `json:"reviewId,omitempty"`
	Asset    string              `json:"assetId,omitempty"`
	Groups   []desktopGroupInput `json:"groups,omitempty"`
	desktopBatchPolicy
}
type desktopTargetState struct {
	Asset    string `json:"assetId"`
	Group    int    `json:"group"`
	Name     string `json:"groupName"`
	State    string `json:"state"`
	Attempt  int    `json:"attempt"`
	Evidence string `json:"receiptId,omitempty"`
}
type desktopBatch struct {
	desktopBatchPolicy
	Snapshot string               `json:"snapshotSha256"`
	Artifact string               `json:"artifactSha256"`
	Version  int64                `json:"version"`
	Current  int                  `json:"currentGroup"`
	Count    int                  `json:"groupCount"`
	State    string               `json:"state"`
	Targets  []desktopTargetState `json:"targets"`
}

func validDesktopGroups(d projectrelease.ReleasePlanDetail, in desktopBatchInput) bool {
	if len(in.Groups) == 0 || len(in.Groups) > len(d.Snapshot.Targets) || len(in.Groups) > 100 {
		return false
	}
	switch in.Gate {
	case "installed":
		if !installerProduct.MatchString(in.Product) || !installerVersion.MatchString(in.ExpectedVersion) || !slices.Contains([]string{"machine", "user"}, in.Scope) || in.Executable != "" {
			return false
		}
	case "running":
		if !installerDigest.MatchString(in.Executable) || in.Product != "" || in.ExpectedVersion != "" || in.Scope != "" {
			return false
		}
	default:
		return false
	}
	assets := map[string]bool{}
	for _, t := range d.Snapshot.Targets {
		assets[t.AssetID] = true
	}
	names := map[string]bool{}
	for _, g := range in.Groups {
		if g.Name == "" || strings.TrimSpace(g.Name) != g.Name || utf8.RuneCountInString(g.Name) > 60 || strings.IndexFunc(g.Name, unicode.IsControl) >= 0 || len(g.Assets) == 0 || names[g.Name] {
			return false
		}
		names[g.Name] = true
		for _, id := range g.Assets {
			if !assets[id] {
				return false
			}
			delete(assets, id)
		}
	}
	return len(assets) == 0
}

func (a *App) readDesktopBatch(ctx context.Context, plan string) (*desktopBatch, error) {
	var b desktopBatch
	e := a.db.Row(ctx, `SELECT gate,product,expected_version,scope,executable_sha256,snapshot_sha256,artifact_sha256,version,current_group,group_count,state FROM release_desktop_batches WHERE plan_id=$1`, plan).Scan(&b.Gate, &b.Product, &b.ExpectedVersion, &b.Scope, &b.Executable, &b.Snapshot, &b.Artifact, &b.Version, &b.Current, &b.Count, &b.State)
	if errors.Is(e, pgx.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	rows, e := a.db.Rows(ctx, `SELECT asset_id,group_number,group_name,state,attempt,COALESCE(evidence_id::text,'') FROM release_desktop_batch_targets WHERE plan_id=$1 ORDER BY group_number,asset_id`, plan)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var t desktopTargetState
		if e = rows.Scan(&t.Asset, &t.Group, &t.Name, &t.State, &t.Attempt, &t.Evidence); e != nil {
			return nil, e
		}
		b.Targets = append(b.Targets, t)
	}
	return &b, rows.Err()
}

func (a *App) createDesktopBatch(ctx context.Context, d projectrelease.ReleasePlanDetail, in desktopBatchInput) error {
	if !validDesktopGroups(d, in) {
		return fault.Invalid
	}
	var outstanding bool
	if e := a.db.Row(ctx, `SELECT EXISTS(SELECT 1 FROM release_installer_definitions WHERE plan_id=$1 AND expires_at>clock_timestamp()) OR EXISTS(SELECT 1 FROM release_desktop_challenges WHERE plan_id=$1 AND observed_at IS NULL AND expires_at>clock_timestamp())`, d.ID).Scan(&outstanding); e != nil {
		return e
	}
	if outstanding {
		return problem(409, "desktop_authorizations_in_use", "请待已发出的安装定义或桌面授权到期，再启用分批。")
	}
	_, e := a.db.Exec(ctx, `INSERT INTO release_desktop_batches(plan_id,project_id,snapshot_sha256,artifact_sha256,gate,product,expected_version,scope,executable_sha256,group_count) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, d.ID, d.Snapshot.ProjectID, d.SnapshotSHA256, d.Snapshot.Artifact.SHA256, in.Gate, in.Product, in.ExpectedVersion, in.Scope, in.Executable, len(in.Groups))
	if e != nil {
		return e
	}
	for i, g := range in.Groups {
		_, e = a.db.Exec(ctx, `INSERT INTO release_desktop_batch_targets(plan_id,asset_id,group_number,group_name,opened_at) SELECT $1,assets.id,$2,$3,CASE WHEN $2::integer=1 THEN clock_timestamp() END FROM unnest($4::uuid[]) AS assets(id)`, d.ID, i+1, g.Name, g.Assets)
		if e != nil {
			return e
		}
	}
	return nil
}
func (a *App) changeDesktopBatch(ctx context.Context, d projectrelease.ReleasePlanDetail, b *desktopBatch, in desktopBatchInput) error {
	if b == nil {
		if in.Action != "create" || in.Version != 0 {
			return fault.Conflict
		}
		return a.createDesktopBatch(ctx, d, in)
	}
	if b.Version != in.Version || b.Snapshot != d.SnapshotSHA256 || b.Artifact != d.Snapshot.Artifact.SHA256 || b.State == "completed" {
		return fault.Conflict
	}
	switch in.Action {
	case "pause":
		if b.State != "active" {
			return fault.Conflict
		}
		b.State = "paused"
	case "resume":
		if b.State != "paused" {
			return fault.Conflict
		}
		b.State = "active"
	case "retry":
		if b.State != "active" || !projectrelease.ValidID(in.Asset) {
			return fault.Conflict
		}
		tag, e := a.db.Exec(ctx, `UPDATE release_desktop_batch_targets SET opened_at=clock_timestamp(),attempt=attempt+1,state='pending',evidence_id=NULL WHERE plan_id=$1 AND asset_id=$2 AND group_number=$3 AND state='failed'`, d.ID, in.Asset, b.Current)
		if e != nil {
			return e
		}
		if tag.RowsAffected() != 1 {
			return fault.Conflict
		}
	case "advance":
		if b.State != "active" {
			return fault.Conflict
		}
		for _, t := range b.Targets {
			if t.Group == b.Current && t.State != "succeeded" {
				return problem(409, "desktop_batch_waiting", "请先取得当前组每台终端的成功回执。")
			}
		}
		if b.Current == b.Count {
			b.State = "completed"
		} else {
			b.Current++
			if _, e := a.db.Exec(ctx, `UPDATE release_desktop_batch_targets SET opened_at=clock_timestamp() WHERE plan_id=$1 AND group_number=$2`, d.ID, b.Current); e != nil {
				return e
			}
		}
	default:
		return fault.Invalid
	}
	_, e := a.db.Exec(ctx, `UPDATE release_desktop_batches SET state=$2,current_group=$3,version=version+1 WHERE plan_id=$1`, d.ID, b.State, b.Current)
	return e
}

func (a *App) routesProjectDesktopBatches(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	const path = "/api/projects/{id}/plans/{planId}/desktop-batches"
	service := projectrelease.New(a.db)
	h("GET "+path+"/archive", a.desktopBatchArchive)
	for _, method := range []string{"GET", "POST"} {
		h(method+" "+path, func(w http.ResponseWriter, r *http.Request) error {
			user, e := a.require(r, "project.manage")
			if e != nil {
				return e
			}
			project, plan := r.PathValue("id"), r.PathValue("planId")
			if !projectrelease.ValidID(project) || !projectrelease.ValidID(plan) {
				return fault.Invalid
			}
			var in desktopBatchInput
			if r.Method == "POST" {
				if e = decode(w, r, &in); e != nil {
					return e
				}
			}
			auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r)))
			var result any
			e = a.db.Within(r.Context(), func(ctx context.Context) error {
				if r.Method == "POST" {
					var id string
					if e := a.db.Row(ctx, "SELECT id FROM release_projects WHERE id=$1 FOR UPDATE", project).Scan(&id); e != nil {
						return e
					}
				}
				d, e := service.ReleasePlan(ctx, user.ID, project, plan)
				if e != nil {
					return e
				}
				if d.Snapshot.Unit.TargetOS != "windows" || !slices.Contains([]string{"desktop", "files"}, d.Snapshot.Unit.Mode) || len(d.Snapshot.Variables) > 0 {
					return fault.Conflict
				}
				for _, t := range d.Snapshot.Targets {
					if e = auth(ctx, user.ID, t.AssetID); e != nil {
						return e
					}
				}
				b, e := a.readDesktopBatch(ctx, plan)
				if e != nil {
					return e
				}
				access, e := service.EnvironmentAccess(ctx, user.ID, project, d.Snapshot.Environment.ID)
				if e != nil {
					return e
				}
				if r.Method == "GET" {
					result = map[string]any{"batch": b, "canDeploy": access.Deploy && !d.ConfigurationChanged, "canPause": access.Operate || access.Deploy}
					return nil
				}
				if in.Snapshot != d.SnapshotSHA256 {
					return fault.Conflict
				}
				if in.Action == "pause" {
					if !access.Operate && !access.Deploy {
						return fault.Denied
					}
				} else if e = service.ValidatePlanReview(ctx, user.ID, project, plan, in.Review, auth); e != nil {
					return e
				}
				if e = a.changeDesktopBatch(ctx, d, b, in); e != nil {
					return e
				}
				result, e = a.readDesktopBatch(ctx, plan)
				if e != nil {
					return e
				}
				return a.audit.Detail(ctx, user.ID, "project.desktop-batch."+in.Action, requestID(r), sourceIP(r), map[string]string{"projectId": project, "planId": plan, "snapshotSha256": d.SnapshotSHA256, "assetId": in.Asset})
			})
			if e != nil {
				return e
			}
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 200, result)
			return nil
		})
	}
}

func (a *App) desktopBatchArchive(w http.ResponseWriter, r *http.Request) error {
	user, e := a.require(r, "project.manage")
	if e != nil {
		return e
	}
	project, plan, asset := r.PathValue("id"), r.PathValue("planId"), r.URL.Query().Get("assetId")
	if !projectrelease.ValidID(project) || !projectrelease.ValidID(plan) || !projectrelease.ValidID(asset) {
		return fault.Invalid
	}
	service := projectrelease.New(a.db)
	auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r)))
	var data []byte
	var digest string
	e = a.db.Within(r.Context(), func(ctx context.Context) error {
		if e := service.ValidatePlanReview(ctx, user.ID, project, plan, r.URL.Query().Get("reviewId"), auth); e != nil {
			return e
		}
		b, e := a.readDesktopBatch(ctx, plan)
		if e != nil {
			return e
		}
		if b == nil || b.State != "active" {
			return fault.Conflict
		}
		found := false
		for _, t := range b.Targets {
			if t.Asset == asset && t.Group == b.Current && t.State == "pending" {
				found = true
				break
			}
		}
		if !found {
			return fault.Conflict
		}
		d, e := service.ReleasePlan(ctx, user.ID, project, plan)
		if e != nil {
			return e
		}
		if d.SnapshotSHA256 != b.Snapshot || d.Snapshot.Artifact.SHA256 != b.Artifact {
			return fault.Conflict
		}
		art, bytes, e := service.ArtifactData(ctx, user.ID, project, d.Snapshot.Artifact.ArtifactID)
		if e != nil {
			return e
		}
		if art.SHA256 != b.Artifact {
			return fault.Conflict
		}
		data, digest = bytes, b.Artifact
		return a.audit.Detail(ctx, user.ID, "project.desktop-batch.archive", requestID(r), sourceIP(r), map[string]string{"projectId": project, "planId": plan, "assetId": asset, "sha256": digest})
	})
	if e != nil {
		return e
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("X-Artifact-SHA256", digest)
	w.Header().Set("Content-Disposition", `attachment; filename="desktop-`+asset+`.zip"`)
	_, e = w.Write(data)
	return e
}
