package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/platform/fault"
)

// Call while holding the project lock used to serialize plan approvals. Existing
// plans keep their normal single-target flow until a distribution is created.
func (a *App) allowDesktopBatchTarget(ctx context.Context, plan, asset string, issued time.Time) error {
	var stage, state string
	var sameGroup bool
	var opened *time.Time
	err := a.db.Row(ctx, `SELECT b.state,t.state,b.current_group=t.group_number,t.opened_at FROM release_desktop_batches b JOIN release_desktop_batch_targets t USING(plan_id) WHERE b.plan_id=$1 AND t.asset_id=$2`, plan, asset).Scan(&stage, &state, &sameGroup, &opened)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !issued.IsZero() && (opened == nil || issued.Before(*opened)) {
		return problem(409, "desktop_batch_stale", "该授权在本次终端尝试之前签发，请重新申请。")
	}
	if stage == "completed" {
		return nil
	}
	if stage != "active" || state != "pending" || !sameGroup || opened == nil {
		return problem(409, "desktop_batch_closed", "该终端尚未放行或本次尝试已结束，请查看终端分批。")
	}
	return nil
}

type desktopBatchProof struct {
	asset, id, gate, product, version, scope, executable, state string
	issued                                                      time.Time
	raw                                                         []byte
}

func (a *App) recordDesktopBatchRun(ctx context.Context, plan string, obs desktopObservation, signed desktopEvidence) error {
	switch obs.State {
	case "running", "failed", "exited", "not_running":
	default:
		return nil
	}
	state := "failed"
	if obs.State == "running" {
		state = "succeeded"
	}
	return a.saveDesktopProof(ctx, plan, desktopBatchProof{asset: obs.AssetID, id: obs.ChallengeID, gate: "running", executable: obs.ExecutableSHA256, state: state, issued: obs.IssuedAt, raw: signed.Payload})
}
func (a *App) recordDesktopBatchInstaller(ctx context.Context, plan string, j installerJournal, issued time.Time, id string) error {
	if !slices.Contains([]string{"install", "upgrade"}, j.Action) {
		return nil
	}
	state := "failed"
	switch j.State {
	case "succeeded", "manual_verified", "recovered_by_detection":
		if j.Detected == nil || versionParts(*j.Detected) != versionParts(j.Expected) {
			return nil
		}
		state = "succeeded"
	case "failed", "failed_to_start", "detection_failed", "manual_cancelled":
	default:
		return nil
	}
	raw, e := json.Marshal(j)
	if e != nil {
		return e
	}
	return a.saveDesktopProof(ctx, plan, desktopBatchProof{asset: j.AssetID, id: id, gate: "installed", product: j.Product, scope: j.Scope, version: j.Expected, state: state, issued: issued, raw: raw})
}
func (a *App) saveDesktopProof(ctx context.Context, plan string, p desktopBatchProof) error {
	var gate, product, version, scope, executable string
	var attempt int
	err := a.db.Row(ctx, `SELECT b.gate,b.product,b.expected_version,b.scope,b.executable_sha256,t.attempt FROM release_desktop_batches b
 JOIN release_desktop_batch_targets t USING(plan_id) WHERE b.plan_id=$1 AND t.asset_id=$2 AND b.state<>'completed' AND t.group_number=b.current_group AND t.opened_at<=$3 AND t.state='pending' FOR UPDATE OF t`, plan, p.asset, p.issued).Scan(&gate, &product, &version, &scope, &executable, &attempt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if p.gate != gate {
		return nil
	}
	if gate == "installed" && (p.product != product || p.scope != scope || versionParts(p.version) != versionParts(version)) {
		return nil
	}
	if gate == "running" && p.executable != executable {
		return nil
	}
	digest := sha256.Sum256(p.raw)
	if _, err = a.db.Exec(ctx, `INSERT INTO release_desktop_batch_receipts(plan_id,asset_id,attempt,receipt_id,result,sha256) VALUES($1,$2,$3,$4,$5,$6)`, plan, p.asset, attempt, p.id, p.state, hex.EncodeToString(digest[:])); err != nil {
		return err
	}
	tag, err := a.db.Exec(ctx, `UPDATE release_desktop_batch_targets SET state=$3,evidence_id=$4 WHERE plan_id=$1 AND asset_id=$2 AND state='pending'`, plan, p.asset, p.state, p.id)
	if err == nil && tag.RowsAffected() != 1 {
		return fault.Conflict
	}
	return err
}
