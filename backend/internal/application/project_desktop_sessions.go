package application

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
)

const desktopChallengeFormat = "nt-desktop-challenge-v1"
const desktopObservationFormat = "nt-desktop-observation-v1"

var desktopSID = regexp.MustCompile(`^S-1-[0-9]{1,15}(-[0-9]{1,10}){1,15}$`)

// The operator verifies this key fingerprint on the target desktop before
// authorizing its user. The key proves user possession, not device attestation.
type desktopIdentity struct {
	SID              string `json:"sid"`
	SessionID        int32  `json:"sessionId"`
	ExecutableSHA256 string `json:"executableSha256"`
	KeySHA256        string `json:"keySha256"`
}
type desktopEnrollment struct {
	desktopIdentity
	Operation string `json:"operation,omitempty"`
	AssetID   string `json:"assetId"`
	ReviewID  string `json:"reviewId,omitempty"`
	PublicKey []byte `json:"publicKey"`
}
type desktopSummary struct {
	desktopIdentity
	Operation   string    `json:"operation,omitempty"`
	ChallengeID string    `json:"challengeId"`
	AssetID     string    `json:"assetId"`
	IssuedAt    time.Time `json:"issuedAt"`
	ExpiresAt   time.Time `json:"expiresAt"`
}
type desktopChallenge struct {
	desktopSummary
	Format         string `json:"format"`
	ProjectID      string `json:"projectId"`
	PlanID         string `json:"planId"`
	SnapshotSHA256 string `json:"snapshotSha256"`
	Nonce          string `json:"nonce"`
}
type desktopObservation struct {
	desktopChallenge
	State      string    `json:"state"`
	ObservedAt time.Time `json:"observedAt"`
}
type desktopEvidence struct {
	Payload   []byte `json:"payload"`
	Signature []byte `json:"signature"`
}
type desktopRecord struct {
	desktopSummary
	State      string     `json:"state"`
	ObservedAt *time.Time `json:"observedAt,omitempty"`
}

func desktopPublicKey(der []byte) (*rsa.PublicKey, error) {
	if len(der) > 1024 {
		return nil, fault.Invalid
	}
	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, fault.Invalid
	}
	rsaKey, ok := key.(*rsa.PublicKey)
	if !ok || rsaKey.N.BitLen() != 3072 || rsaKey.E != 65537 {
		return nil, fault.Invalid
	}
	return rsaKey, nil
}
func (v desktopEnrollment) validate() error {
	if v.Operation != "" && v.Operation != "launch" && v.Operation != "enable_login" {
		return fault.Invalid
	}
	if !projectrelease.ValidID(v.AssetID) || (v.ReviewID != "" && !projectrelease.ValidID(v.ReviewID)) || !desktopSID.MatchString(v.SID) || v.SessionID <= 0 || !installerDigest.MatchString(v.ExecutableSHA256) {
		return fault.Invalid
	}
	if _, err := desktopPublicKey(v.PublicKey); err != nil {
		return err
	}
	sum := sha256.Sum256(v.PublicKey)
	if hex.EncodeToString(sum[:]) != v.KeySHA256 {
		return fault.Invalid
	}
	return nil
}
func (v desktopEvidence) observation() (desktopObservation, error) {
	var out desktopObservation
	if len(v.Payload) == 0 || len(v.Payload) > 4096 || !utf8.Valid(v.Payload) || len(v.Signature) != 384 {
		return out, fault.Invalid
	}
	// The signature covers exactly one value per field. All fields in this
	// protocol version are required scalars. Reject case aliases and duplicate
	// keys that otherwise have different meanings to different JSON readers.
	fields := []string{"sid", "sessionId", "executableSha256", "keySha256", "challengeId", "assetId", "issuedAt", "expiresAt",
		"format", "projectId", "planId", "snapshotSha256", "nonce", "state", "observedAt"}
	d := json.NewDecoder(bytes.NewReader(v.Payload))
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return out, fault.Invalid
	}
	operationFound := false
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if key == "operation" && !operationFound && err == nil {
			value, e := d.Token()
			if e != nil || value != "launch" && value != "enable_login" {
				return out, fault.Invalid
			}
			operationFound = true
			continue
		}
		i := slices.Index(fields, key)
		if err != nil || !ok || i < 0 {
			return out, fault.Invalid
		}
		fields = slices.Delete(fields, i, i+1)
		if value, err := d.Token(); err != nil || value == nil {
			return out, fault.Invalid
		} else if _, nested := value.(json.Delim); nested {
			return out, fault.Invalid
		}
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') || len(fields) > 0 {
		return out, fault.Invalid
	}
	if _, err := d.Token(); err != io.EOF {
		return out, fault.Invalid
	}
	if err := json.Unmarshal(v.Payload, &out); err != nil || out.Format != desktopObservationFormat ||
		!projectrelease.ValidID(out.ChallengeID) || out.ObservedAt.IsZero() {
		return out, fault.Invalid
	}
	valid := slices.Contains([]string{"running", "not_running", "exited", "failed"}, out.State)
	if out.Operation == "launch" {
		valid = slices.Contains([]string{"claim", "running", "exited", "failed"}, out.State)
	}
	if out.Operation == "enable_login" {
		valid = slices.Contains([]string{"claim", "waiting_login", "failed"}, out.State)
	}
	if !valid {
		return out, fault.Invalid
	}
	return out, nil
}

func (a *App) routesProjectDesktopSessions(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	const base = "/api/projects/{id}/plans/{planId}/desktop-session"
	h("POST "+base+"/claim", a.claimDesktopAction)
	s := projectrelease.New(a.db)
	for _, route := range []string{"GET " + base, "POST " + base + "/challenges", "POST " + base + "/observations"} {
		h(route, func(w http.ResponseWriter, r *http.Request) error {
			user, err := a.require(r, "project.manage")
			if err != nil {
				return err
			}
			project, plan := r.PathValue("id"), r.PathValue("planId")
			if !projectrelease.ValidID(project) || !projectrelease.ValidID(plan) {
				return fault.Invalid
			}
			var enrollment desktopEnrollment
			var signed desktopEvidence
			var observation desktopObservation
			switch route {
			case "POST " + base + "/challenges":
				if err = decode(w, r, &enrollment); err != nil {
					return err
				}
				if err = enrollment.validate(); err != nil {
					return err
				}
			case "POST " + base + "/observations":
				if err = decode(w, r, &signed); err != nil {
					return err
				}
				if observation, err = signed.observation(); err != nil {
					return err
				}
				if observation.State == "claim" {
					return fault.Invalid
				}
			}
			var result any
			auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r)))
			err = a.db.Within(r.Context(), func(c context.Context) error {
				if r.Method == "POST" {
					// Serialize authorization with project, plan and approval changes
					// and serialize capacity/replay checks across API replicas.
					var locked string
					if e := a.db.Row(c, `SELECT id FROM release_projects WHERE id=$1 FOR UPDATE`, project).Scan(&locked); e != nil {
						return e
					}
				}
				p, e := s.ReleasePlan(c, user.ID, project, plan)
				if e != nil {
					return e
				}
				if p.Snapshot.Unit.TargetOS != "windows" || !slices.Contains([]string{"desktop", "files"}, p.Snapshot.Unit.Mode) || len(p.Snapshot.Variables) > 0 {
					return fault.Conflict
				}
				if r.Method == "GET" {
					result, e = a.listDesktopSessions(c, s, p, user.ID, auth)
					return e
				}
				var action string
				var summary desktopSummary
				if route == "POST "+base+"/challenges" {
					if e = s.ValidatePlanReview(c, user.ID, project, plan, enrollment.ReviewID, auth); e != nil {
						return e
					}
					if e = a.allowDesktopBatchTarget(c, plan, enrollment.AssetID, time.Time{}); e != nil {
						return e
					}
					var challenge desktopChallenge
					challenge, e = a.issueDesktopChallenge(c, p, user.ID, enrollment)
					if e == nil && enrollment.Operation != "" {
						_, e = a.db.Exec(c, "UPDATE release_desktop_challenges SET request_ip=$2 WHERE id=$1", challenge.ChallengeID, sourceIP(r))
					}
					summary, result, action = challenge.desktopSummary, challenge, "project.desktop-session.authorized"
				} else {
					var item desktopRecord
					item, e = a.consumeDesktopChallenge(c, s, p, user.ID, observation, signed, auth)
					if e == nil {
						e = a.recordDesktopBatchRun(c, plan, observation, signed)
					}
					summary, result, action = item.desktopSummary, item, "project.desktop-session.observed"
				}
				if e != nil {
					return e
				}
				return a.audit.Detail(c, user.ID, action, requestID(r), sourceIP(r), map[string]string{
					"projectId": project, "planId": plan, "assetId": summary.AssetID, "challengeId": summary.ChallengeID,
					"keySha256": summary.KeySHA256, "executableSha256": summary.ExecutableSHA256, "snapshotSha256": p.SnapshotSHA256,
					"operation": summary.Operation,
				})
			})
			if err != nil {
				return err
			}
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 200, result)
			return nil
		})
	}
}
func (a *App) issueDesktopChallenge(ctx context.Context, p projectrelease.ReleasePlanDetail, actor string, in desktopEnrollment) (desktopChallenge, error) {
	var out desktopChallenge
	isTarget := slices.ContainsFunc(p.Snapshot.Targets, func(t projectrelease.PlanTarget) bool { return t.AssetID == in.AssetID })
	if !isTarget {
		return out, fault.Invalid
	}
	var now time.Time
	var live, own int
	if err := a.db.Row(ctx, `SELECT clock_timestamp(),count(*),count(*) FILTER(WHERE operator_id=$2) FROM release_desktop_challenges WHERE plan_id=$1 AND observed_at IS NULL AND expires_at>clock_timestamp()`, p.ID, actor).Scan(&now, &live, &own); err != nil {
		return out, err
	}
	if live >= 32 || own >= 8 {
		return out, problem(409, "desktop_challenge_limit", "已有未使用的桌面授权，请完成观察或等待授权到期。")
	}
	// The immutable audit retains the action; the plan keeps its latest 100
	// completed/expired observations and all currently usable challenges.
	if _, err := a.db.Exec(ctx, `DELETE FROM release_desktop_challenges WHERE id IN (SELECT id FROM release_desktop_challenges WHERE plan_id=$1 AND (observed_at IS NOT NULL OR expires_at<=clock_timestamp()) ORDER BY issued_at DESC,id OFFSET 100)`, p.ID); err != nil {
		return out, err
	}
	now = now.UTC()
	expires := now.Add(5 * time.Minute)
	if in.ReviewID != "" {
		var reviewExpiry time.Time
		if err := a.db.Row(ctx, `SELECT expires_at FROM release_plan_reviews WHERE id=$1 AND plan_id=$2`, in.ReviewID, p.ID).Scan(&reviewExpiry); err != nil {
			return out, err
		}
		if reviewExpiry.Before(expires) {
			expires = reviewExpiry.UTC()
		}
		if !expires.After(now) {
			return out, fault.Conflict
		}
	}
	var nonce [32]byte
	rand.Read(nonce[:])
	out = desktopChallenge{
		desktopSummary: desktopSummary{
			Operation:       in.Operation,
			desktopIdentity: in.desktopIdentity, ChallengeID: uuid.NewString(), AssetID: in.AssetID,
			IssuedAt: now, ExpiresAt: expires,
		},
		Format: desktopChallengeFormat, ProjectID: p.Snapshot.ProjectID, PlanID: p.ID,
		SnapshotSHA256: p.SnapshotSHA256, Nonce: hex.EncodeToString(nonce[:]),
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return out, err
	}
	_, err = a.db.Exec(ctx, `INSERT INTO release_desktop_challenges
		(id,project_id,plan_id,asset_id,operator_id,review_id,issued_at,expires_at,challenge,public_key)
		VALUES($1,$2,$3,$4,$5,NULLIF($6,'')::uuid,$7,$8,$9,$10)`,
		out.ChallengeID, out.ProjectID, out.PlanID, out.AssetID, actor, in.ReviewID, now, expires, raw, in.PublicKey)
	return out, err
}
func (a *App) consumeDesktopChallenge(ctx context.Context, s *projectrelease.Service, p projectrelease.ReleasePlanDetail, actor string, obs desktopObservation, signed desktopEvidence, auth projectrelease.ReviewAuthorize) (desktopRecord, error) {
	var out desktopRecord
	var raw, der []byte
	var review string
	var now time.Time
	err := a.db.Row(ctx, `SELECT challenge,public_key,coalesce(review_id::text,''),clock_timestamp()
		FROM release_desktop_challenges WHERE id=$1 AND project_id=$2 AND plan_id=$3 AND operator_id=$4
		AND observed_at IS NULL AND expires_at>clock_timestamp() AND (NOT challenge ? 'operation' OR claimed_at IS NOT NULL) FOR UPDATE`,
		obs.ChallengeID, p.Snapshot.ProjectID, p.ID, actor).Scan(&raw, &der, &review, &now)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, fault.Conflict
	}
	if err != nil {
		return out, err
	}
	if err = s.ValidatePlanReview(ctx, actor, p.Snapshot.ProjectID, p.ID, review, auth); err != nil {
		return out, err
	}
	var expected desktopChallenge
	if err = json.Unmarshal(raw, &expected); err != nil {
		return out, err
	}
	binding := obs.desktopChallenge
	binding.Format = desktopChallengeFormat
	binding.IssuedAt = binding.IssuedAt.UTC()
	binding.ExpiresAt = binding.ExpiresAt.UTC()
	if binding != expected || expected.SnapshotSHA256 != p.SnapshotSHA256 ||
		obs.ObservedAt.Before(expected.IssuedAt) || !obs.ObservedAt.Before(expected.ExpiresAt) ||
		obs.ObservedAt.After(now.Add(30*time.Second)) {
		return out, fault.Conflict
	}
	key, err := desktopPublicKey(der)
	if err != nil {
		return out, err
	}
	sum := sha256.Sum256(signed.Payload)
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], signed.Signature) != nil {
		return out, fault.Denied
	}
	tag, err := a.db.Exec(ctx, `UPDATE release_desktop_challenges SET observed_at=$2,state=$3,payload=$4,signature=$5 WHERE id=$1 AND observed_at IS NULL AND expires_at>clock_timestamp()`, expected.ChallengeID, obs.ObservedAt, obs.State, signed.Payload, signed.Signature)
	if err != nil {
		return out, err
	}
	if tag.RowsAffected() != 1 {
		return out, fault.Conflict
	}
	return desktopRecord{desktopSummary: expected.desktopSummary, State: obs.State, ObservedAt: &obs.ObservedAt}, nil
}
func (a *App) listDesktopSessions(ctx context.Context, s *projectrelease.Service, p projectrelease.ReleasePlanDetail, actor string, auth projectrelease.ReviewAuthorize) (any, error) {
	access, err := s.EnvironmentAccess(ctx, actor, p.Snapshot.ProjectID, p.Snapshot.Environment.ID)
	if err != nil {
		return nil, err
	}
	allowed := make(map[string]bool)
	for _, t := range p.Snapshot.Targets {
		err = auth(ctx, actor, t.AssetID)
		if err == nil {
			allowed[t.AssetID] = true
		} else if !errors.Is(err, fault.Denied) {
			return nil, err
		}
	}
	rows, err := a.db.Rows(ctx, `SELECT challenge,COALESCE(state,CASE WHEN claimed_at IS NOT NULL AND expires_at<=clock_timestamp() THEN 'unconfirmed' WHEN expires_at<=clock_timestamp() THEN 'expired' WHEN claimed_at IS NOT NULL THEN 'claimed' ELSE 'pending' END),observed_at FROM release_desktop_challenges WHERE project_id=$1 AND plan_id=$2 ORDER BY issued_at DESC,id LIMIT 132`, p.Snapshot.ProjectID, p.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []desktopRecord{}
	for rows.Next() {
		var raw []byte
		var row desktopRecord
		if err = rows.Scan(&raw, &row.State, &row.ObservedAt); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &row.desktopSummary); err != nil {
			return nil, err
		}
		if allowed[row.AssetID] {
			items = append(items, row)
		}
	}
	return map[string]any{"items": items, "supportsDesktopActions": true, "canAuthorize": access.Deploy && !p.ConfigurationChanged && len(allowed) > 0 && len(allowed) == len(p.Snapshot.Targets)}, rows.Err()
}
