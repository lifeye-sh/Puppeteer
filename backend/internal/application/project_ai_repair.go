package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectrunner"
)

type repairSource struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Asset  string `json:"assetId"`
	State  string `json:"state"`
	Reason string `json:"reason"`
}

type repairDecision struct {
	CaseID string `json:"caseId"`
	Action string `json:"action"`
	Reason string `json:"reason"`
}

type repairCase struct {
	ID        string          `json:"id"`
	Source    repairSource    `json:"source"`
	Allowed   string          `json:"allowedAction"`
	State     string          `json:"state"`
	Created   time.Time       `json:"createdAt"`
	Expires   time.Time       `json:"expiresAt"`
	Decision  *repairDecision `json:"decision,omitempty"`
	Turn      string          `json:"turnId,omitempty"`
	Model     string          `json:"model,omitempty"`
	Operation string          `json:"operationId,omitempty"`
	Outcome   string          `json:"outcome,omitempty"`
	NewPlan   string          `json:"changePlanId,omitempty"`
	Prompt    string          `json:"prompt,omitempty"`
	Review    string          `json:"-"`
	Actor     string          `json:"-"`
	Snapshot  string          `json:"snapshotSha256"`
	Own       bool            `json:"own"`
	Automatic bool            `json:"automatic"`
}

func repairPrompt(v repairCase) string {
	return fmt.Sprintf("请分析这份发布故障记录。编号 %s，执行器 %s，运行状态 %s，系统原因码 %q。若事实不足，请选择 change_plan 或 no_action。只返回一个 JSON 对象，包含 caseId、action 和 reason。caseId 填此编号。action 仅限 reconcile_receipt（核实未决回执）、restart_service（重启本次发布的服务）、change_plan（另建变更计划）、no_action（无需操作）。reason 仅限 uncertain_result、service_health、configuration、insufficient_evidence。", v.ID, v.Source.Kind, v.Source.State, v.Source.Reason)
}

func parseRepairDecision(raw, id string) (repairDecision, error) {
	var d repairDecision
	if len(raw) > 1024 {
		return d, fault.Invalid
	}
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "```json\n") && strings.HasSuffix(raw, "\n```") {
		raw = strings.TrimSuffix(strings.TrimPrefix(raw, "```json\n"), "\n```")
	}
	if projectrunner.DecodeBounded([]byte(raw), &d) != nil || d.CaseID != id ||
		!slices.Contains([]string{"reconcile_receipt", "restart_service", "change_plan", "no_action"}, d.Action) ||
		!slices.Contains([]string{"uncertain_result", "service_health", "configuration", "insufficient_evidence"}, d.Reason) {
		return repairDecision{}, fault.Invalid
	}
	return d, nil
}

func repairCanRun(s repairSource, action string) bool {
	switch action {
	case "reconcile_receipt":
		return s.State == "unknown" && s.Reason != "restored_requires_review"
	case "restart_service":
		return s.State == "failed" && (s.Kind == "systemd" || s.Kind == "windows-service")
	}
	return false
}

func (a *App) aiRepairEnabled(c context.Context) error {
	svc := a.aiService()
	if err := svc.RequireExecution(c); err != nil {
		return err
	}
	settings, err := svc.Settings(c)
	if err != nil {
		return err
	}
	if !settings.Enabled || !settings.ReadonlyEnabled {
		return fault.Denied
	}
	return nil
}

const repairQuery = `SELECT f.id,f.source_run_id,f.source_kind,f.asset_id,f.source_state,f.source_reason,f.allowed_action,f.state,
 f.created_at,f.expires_at,f.decision,COALESCE(f.turn_id::text,''),COALESCE(f.model,''),COALESCE(f.change_plan_id::text,''),
 f.actor_id,COALESCE(f.review_id::text,''),f.snapshot_sha256,f.prompt,f.auto_apply,COALESCE(o.id::text,w.id::text,''),
 CASE WHEN f.state='dispatched' THEN COALESCE(o.state,w.state,CASE WHEN f.allowed_action='reconcile_receipt' THEN r.state END,'pending') ELSE '' END
 FROM release_ai_repairs f LEFT JOIN release_recovery_runs r ON r.kind=f.source_kind AND r.id=f.source_run_id AND r.plan_id=f.plan_id
 LEFT JOIN release_service_operations o ON f.source_kind='systemd' AND o.project_id=f.project_id AND o.actor_id=f.actor_id AND o.idempotency_key=f.id AND o.source_run_id=f.source_run_id
 LEFT JOIN release_windows_operations w ON f.source_kind='windows-service' AND w.project_id=f.project_id AND w.actor_id=f.actor_id AND w.idempotency_key=f.id AND w.source_run_id=f.source_run_id`

func readRepair(row interface{ Scan(...any) error }, actor string) (repairCase, error) {
	var v repairCase
	var raw []byte
	err := row.Scan(&v.ID, &v.Source.ID, &v.Source.Kind, &v.Source.Asset, &v.Source.State, &v.Source.Reason, &v.Allowed, &v.State, &v.Created, &v.Expires, &raw, &v.Turn, &v.Model, &v.NewPlan, &v.Actor, &v.Review, &v.Snapshot, &v.Prompt, &v.Automatic, &v.Operation, &v.Outcome)
	if err != nil {
		return v, err
	}
	if len(raw) > 0 {
		if err = json.Unmarshal(raw, &v.Decision); err != nil {
			return v, err
		}
	}
	v.Own = v.Actor == actor
	return v, nil
}

type repairRequest struct {
	a                                 *App
	actor, project, plan, ip, request string
}

func (q repairRequest) audit(c context.Context, id, action string, fields map[string]string) error {
	if fields == nil {
		fields = map[string]string{}
	}
	fields["projectId"], fields["planId"], fields["repairId"] = q.project, q.plan, id
	return q.a.audit.Detail(c, q.actor, "project.ai-repair."+action, q.request, q.ip, fields)
}

func (q repairRequest) source(c context.Context, id string) (repairSource, error) {
	var s repairSource
	e := q.a.db.Row(c, `SELECT id,kind,asset_id,state,reason FROM release_recovery_runs WHERE project_id=$1 AND plan_id=$2 AND id=$3`, q.project, q.plan, id).Scan(&s.ID, &s.Kind, &s.Asset, &s.State, &s.Reason)
	return s, e
}

func (q repairRequest) list(c context.Context) (any, error) {
	if _, e := q.a.recoveryAccess(c, q.actor, q.project, q.plan, q.ip); e != nil {
		return nil, e
	}
	runs, e := q.a.db.Rows(c, `SELECT id,kind,asset_id,state,reason FROM release_recovery_runs WHERE project_id=$1 AND plan_id=$2 AND state IN ('failed','unknown') ORDER BY deadline DESC NULLS LAST,id LIMIT 100`, q.project, q.plan)
	if e != nil {
		return nil, e
	}
	sources := []repairSource{}
	for runs.Next() {
		var s repairSource
		if e = runs.Scan(&s.ID, &s.Kind, &s.Asset, &s.State, &s.Reason); e != nil {
			runs.Close()
			return nil, e
		}
		sources = append(sources, s)
	}
	runs.Close()
	if e = runs.Err(); e != nil {
		return nil, e
	}
	rows, e := q.a.db.Rows(c, repairQuery+` WHERE f.project_id=$1 AND f.plan_id=$2 ORDER BY f.created_at DESC,f.id LIMIT 100`, q.project, q.plan)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	cases := []repairCase{}
	for rows.Next() {
		v, e := readRepair(rows, q.actor)
		if e != nil {
			return nil, e
		}
		cases = append(cases, v)
	}
	return map[string]any{"sources": sources, "items": cases}, rows.Err()
}

type repairGrant struct {
	ID        string `json:"id"`
	Source    string `json:"sourceRunId"`
	Allowed   string `json:"allowedAction"`
	Snapshot  string `json:"snapshotSha256"`
	Review    string `json:"reviewId"`
	Automatic bool   `json:"automatic"`
}

func (q repairRequest) grant(c context.Context, in repairGrant) error {
	if !projectrelease.ValidID(in.ID) || !projectrelease.ValidID(in.Source) || !slices.Contains([]string{"advice", "reconcile_receipt", "restart_service"}, in.Allowed) || in.Review != "" && !projectrelease.ValidID(in.Review) {
		return fault.Invalid
	}
	if err := q.a.aiRepairEnabled(c); err != nil {
		return err
	}
	p, e := q.a.recoveryAccess(c, q.actor, q.project, q.plan, q.ip)
	if e != nil {
		return e
	}
	if p.SnapshotSHA256 != in.Snapshot {
		return fault.Conflict
	}
	existing, err := readRepair(q.a.db.Row(c, repairQuery+" WHERE f.id=$1 AND f.plan_id=$2 AND f.project_id=$3", in.ID, q.plan, q.project), q.actor)
	if err == nil {
		if existing.Own && existing.Source.ID == in.Source && existing.Allowed == in.Allowed && existing.Review == in.Review && existing.Automatic == in.Automatic {
			return nil
		}
		return fault.Conflict
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	s, e := q.source(c, in.Source)
	if e != nil {
		return e
	}
	if s.State != "failed" && s.State != "unknown" {
		return fault.Conflict
	}
	if in.Allowed != "advice" {
		if p.ConfigurationChanged || !repairCanRun(s, in.Allowed) {
			return fault.Conflict
		}
		if e = q.review(c, in.Review); e != nil {
			return e
		}
	}
	if _, e = q.a.db.Exec(c, `UPDATE release_ai_repairs SET state='cancelled' WHERE plan_id=$1 AND state IN ('awaiting_model','ready') AND expires_at<=clock_timestamp()`, q.plan); e != nil {
		return e
	}
	var count int
	if e = q.a.db.Row(c, "SELECT count(*) FROM release_ai_repairs WHERE plan_id=$1", q.plan).Scan(&count); e != nil {
		return e
	}
	if count >= 1000 {
		return fault.Conflict
	}
	tag, e := q.a.db.Exec(c, `INSERT INTO release_ai_repairs(id,project_id,plan_id,asset_id,actor_id,source_run_id,source_kind,source_state,source_reason,snapshot_sha256,allowed_action,review_id,prompt,source_ip,auto_apply)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,NULLIF($12,'')::uuid,$13,$14,$15) ON CONFLICT DO NOTHING`,
		in.ID, q.project, q.plan, s.Asset, q.actor, s.ID, s.Kind, s.State, s.Reason, in.Snapshot, in.Allowed, in.Review, repairPrompt(repairCase{ID: in.ID, Source: s}), q.ip, in.Automatic)
	if e != nil {
		return e
	}
	if tag.RowsAffected() != 1 {
		return fault.Conflict
	}
	return q.audit(c, in.ID, "authorized", map[string]string{"sourceRunId": s.ID, "allowedAction": in.Allowed, "snapshotSha256": in.Snapshot, "reviewId": in.Review})
}

func (q repairRequest) review(c context.Context, id string) error {
	return projectrelease.New(q.a.db).ValidatePlanReview(c, q.actor, q.project, q.plan, id, projectrelease.ReviewAuthorize(q.a.projectProbeAuthorization(q.ip)))
}

func (q repairRequest) importDecision(c context.Context, v repairCase, p projectrelease.ReleasePlanDetail) error {
	if v.Turn != "" {
		return nil
	}
	if v.State != "awaiting_model" || !time.Now().Before(v.Expires) {
		return fault.Conflict
	}
	if e := q.a.aiRepairEnabled(c); e != nil {
		return e
	}
	var turn, model, out string
	e := q.a.db.Row(c, `SELECT t.id,t.model,t.output FROM ai_turns t JOIN ai_conversations a ON a.id=t.conversation_id
 WHERE a.user_id=$1 AND t.user_id=$1 AND a.context_type='project-unit' AND a.context_id=$2 AND t.prompt=$3 AND t.state='succeeded'
 AND t.created_at>=$4 AND t.created_at<$5 ORDER BY t.created_at DESC,t.id DESC LIMIT 1`, q.actor, p.UnitID, v.Prompt, v.Created, v.Expires).Scan(&turn, &model, &out)
	if errors.Is(e, pgx.ErrNoRows) {
		return problem(409, "repair_analysis_missing", "请先在本次分析对话中发送预填问题，等待 AI 回答后再读取建议。")
	}
	if e != nil {
		return e
	}
	d, e := parseRepairDecision(out, v.ID)
	if e != nil {
		return problem(422, "repair_analysis_invalid", "模型回答未符合动作格式，可重新发送原问题。")
	}
	state := "change_required"
	if d.Action == "no_action" {
		state = "dismissed"
	} else if d.Action == v.Allowed && repairCanRun(v.Source, d.Action) && !p.ConfigurationChanged {
		state = "ready"
	}
	raw, _ := json.Marshal(d)
	if _, e = q.a.db.Exec(c, `UPDATE release_ai_repairs SET turn_id=$2,model=$3,decision=$4,state=$5,model_output=$6 WHERE id=$1`, v.ID, turn, model, raw, state, out); e != nil {
		return e
	}
	return q.audit(c, v.ID, "suggested", map[string]string{"turnId": turn, "action": d.Action, "reason": d.Reason, "state": state})
}

func (a *App) routesProjectAIRepairs(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	const base = "/api/projects/{id}/plans/{planId}/ai-repairs"
	for _, route := range []string{"GET " + base, "GET " + base + "/{repairId}/evidence", "POST " + base, "POST " + base + "/{repairId}/{action}"} {
		h(route, func(w http.ResponseWriter, r *http.Request) error {
			u, e := a.require(r, "project.manage")
			if e != nil {
				return e
			}
			q := repairRequest{a: a, actor: u.ID, project: r.PathValue("id"), plan: r.PathValue("planId"), ip: sourceIP(r), request: requestID(r)}
			caseID, action := r.PathValue("repairId"), r.PathValue("action")
			var in repairGrant
			var change struct {
				Version string `json:"releaseVersionId"`
			}
			if r.Method == "POST" {
				var payload any = &struct{}{}
				if caseID == "" {
					payload = &in
				} else if !projectrelease.ValidID(caseID) {
					return fault.Invalid
				} else if action == "new-plan" {
					payload = &change
				}
				if e = decode(w, r, payload); e != nil {
					return e
				}
			}
			var output any
			var execute *repairCase
			if action == "new-plan" {
				release, ok := a.tryHeavy()
				if !ok {
					return fault.Conflict
				}
				defer release()
			}
			e = a.db.Within(r.Context(), func(c context.Context) error {
				if r.Method == "GET" {
					var e error
					if caseID == "" {
						output, e = q.list(c)
					} else {
						output, e = q.evidence(c, caseID)
					}
					return e
				}
				// Acquire the project writer lock before the read paths also used by release operations.
				var locked string
				if e := a.db.Row(c, "SELECT id FROM release_projects WHERE id=$1 FOR UPDATE", q.project).Scan(&locked); e != nil {
					return e
				}
				if caseID == "" {
					return q.grant(c, in)
				}
				p, e := a.recoveryAccess(c, u.ID, q.project, q.plan, q.ip)
				if e != nil {
					return e
				}
				v, e := readRepair(a.db.Row(c, repairQuery+" WHERE f.id=$1 AND f.project_id=$2 AND f.plan_id=$3 FOR UPDATE OF f", caseID, q.project, q.plan), u.ID)
				if e != nil {
					return e
				}
				if !v.Own {
					return fault.Denied
				}
				switch action {
				case "analyze":
					return q.importDecision(c, v, p)
				case "cancel":
					if v.State == "cancelled" {
						return nil
					}
					if v.State != "awaiting_model" && v.State != "ready" {
						return fault.Conflict
					}
					if _, e = a.db.Exec(c, "UPDATE release_ai_repairs SET state='cancelled' WHERE id=$1", v.ID); e != nil {
						return e
					}
					return q.audit(c, v.ID, "cancelled", nil)
				case "new-plan":
					id, e := q.newPlan(c, v, p, change.Version)
					if e != nil {
						return e
					}
					output = map[string]string{"id": id}
					return nil
				case "execute":
					execute, e = q.prepareExecution(c, v, p)
					return e
				default:
					return fault.Invalid
				}
			})
			if e != nil {
				return e
			}
			if execute != nil {
				if e = q.execute(r.Context(), *execute); e != nil {
					return e
				}
			}
			w.Header().Set("Cache-Control", "no-store")
			if output == nil {
				w.WriteHeader(http.StatusNoContent)
			} else {
				writeJSON(w, 200, output)
			}
			return nil
		})
	}
}
