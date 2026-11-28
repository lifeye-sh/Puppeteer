package application

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
)

type installerJournal struct {
	PlanID            string     `json:"planId"`
	AssetID           string     `json:"assetId"`
	Snapshot          string     `json:"snapshotSha256"`
	Definition        string     `json:"definitionSha256"`
	Policy            string     `json:"policySha256"`
	Artifact          string     `json:"artifactSha256"`
	Product           string     `json:"product"`
	Scope             string     `json:"scope"`
	Action            string     `json:"action"`
	Expected          string     `json:"expectedVersion"`
	Previous          *string    `json:"previousVersion"`
	Detected          *string    `json:"detectedVersion"`
	AbsenceConfirmed  bool       `json:"absenceConfirmed,omitempty"`
	Boot              string     `json:"boot"`
	State             string     `json:"state"`
	ExitCode          *int32     `json:"exitCode"`
	UpdatedAt         time.Time  `json:"updatedAt"`
	RebootRequestedAt *time.Time `json:"rebootRequestedAt,omitempty"`
}
type installerObservation struct {
	ID         string           `json:"id"`
	Source     string           `json:"source"`
	Version    int64            `json:"version"`
	ImportedAt time.Time        `json:"importedAt"`
	Journal    installerJournal `json:"journal"`
}

var installerProduct = regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}$`)
var installerDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)
var installerVersion = regexp.MustCompile(`^[0-9]{1,9}(\.[0-9]{1,9}){1,3}$`)

func versionParts(s string) [4]int {
	var v [4]int
	for i, p := range strings.Split(s, ".") {
		v[i], _ = strconv.Atoi(p)
	}
	return v
}
func (j *installerJournal) validate(now time.Time) error {
	j.PlanID = strings.ToLower(j.PlanID)
	j.AssetID = strings.ToLower(j.AssetID)
	for _, s := range []*string{&j.Snapshot, &j.Definition, &j.Policy, &j.Artifact} {
		*s = strings.ToLower(*s)
		if !installerDigest.MatchString(*s) {
			return fault.Invalid
		}
	}
	tick, err := strconv.ParseInt(j.Boot, 10, 64)
	if err != nil || tick <= 0 || strconv.FormatInt(tick, 10) != j.Boot || !projectrelease.ValidID(j.PlanID) || !projectrelease.ValidID(j.AssetID) || !installerProduct.MatchString(j.Product) || !slices.Contains([]string{"user", "machine"}, j.Scope) || !slices.Contains([]string{"install", "upgrade", "repair", "uninstall", "downgrade"}, j.Action) {
		return fault.Invalid
	}
	if !installerVersion.MatchString(j.Expected) || j.Previous != nil && !installerVersion.MatchString(*j.Previous) || j.Detected != nil && !installerVersion.MatchString(*j.Detected) || j.UpdatedAt.IsZero() || j.UpdatedAt.After(now.Add(5*time.Minute)) {
		return fault.Invalid
	}
	if j.RebootRequestedAt != nil && (j.RebootRequestedAt.IsZero() || j.RebootRequestedAt.After(j.UpdatedAt) || !slices.Contains([]string{"reboot_pending", "succeeded", "detection_failed"}, j.State)) {
		return fault.Invalid
	}
	// Only a checked uninstall may attest that the product is absent. A missing
	// detectedVersion alone also represents unavailable detection in older journals.
	if j.AbsenceConfirmed != (j.Action == "uninstall" && j.State == "manual_verified") {
		return fault.Invalid
	}
	matches := j.Action == "uninstall" && j.Detected == nil || j.Action != "uninstall" && j.Detected != nil && versionParts(*j.Detected) == versionParts(j.Expected)
	switch j.State {
	case "manual_required", "manual_verified", "manual_cancelled":
		if j.ExitCode != nil {
			return fault.Invalid
		}
		switch j.Action {
		case "install":
			if j.Previous != nil {
				return fault.Invalid
			}
		case "upgrade":
			if j.Previous == nil {
				return fault.Invalid
			}
			previous, expected := versionParts(*j.Previous), versionParts(j.Expected)
			if slices.Compare(previous[:], expected[:]) >= 0 {
				return fault.Invalid
			}
		case "uninstall":
			if j.Previous == nil || versionParts(*j.Previous) != versionParts(j.Expected) {
				return fault.Invalid
			}
		default:
			return fault.Invalid
		}
		if j.State == "manual_verified" {
			if !matches {
				return fault.Invalid
			}
		} else if !journalSameValue(j.Detected, j.Previous) {
			return fault.Invalid
		}
	case "running", "failed_to_start":
		if j.ExitCode != nil {
			return fault.Invalid
		}
	case "recovered_by_detection":
		if j.ExitCode != nil || !matches {
			return fault.Invalid
		}
	case "failed", "verifying", "reboot_pending":
		if j.ExitCode == nil {
			return fault.Invalid
		}
	case "succeeded":
		if j.ExitCode == nil || !matches {
			return fault.Invalid
		}
	case "detection_failed":
		if matches {
			return fault.Invalid
		}
	default:
		return fault.Invalid
	}
	return nil
}
func journalSameDate(a, b *time.Time) bool {
	return a == nil && b == nil || a != nil && b != nil && a.Equal(*b)
}
func journalSameValue[T comparable](a, b *T) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}
func journalTransition(old, next installerJournal) (changed bool, err error) {
	if old.Policy != next.Policy || old.Boot != next.Boot || old.Expected != next.Expected || !journalSameValue(old.Previous, next.Previous) || old.ExitCode != nil && !journalSameValue(old.ExitCode, next.ExitCode) || old.RebootRequestedAt != nil && !journalSameDate(old.RebootRequestedAt, next.RebootRequestedAt) {
		return false, fault.Conflict
	}
	if old.State == next.State && journalSameValue(old.Detected, next.Detected) && journalSameValue(old.ExitCode, next.ExitCode) && journalSameDate(old.RebootRequestedAt, next.RebootRequestedAt) {
		return false, nil
	}
	if !next.UpdatedAt.After(old.UpdatedAt) {
		return false, fault.Conflict
	}
	switch old.State {
	case "running": // Local polling can skip intermediate verifying or reboot_pending records.
		if slices.Contains([]string{"manual_required", "manual_verified", "manual_cancelled"}, next.State) {
			return false, fault.Conflict
		}
	case "manual_required":
		if next.State != "manual_verified" && next.State != "manual_cancelled" {
			return false, fault.Conflict
		}
		if next.State == "manual_cancelled" && !journalSameValue(old.Detected, next.Detected) {
			return false, fault.Conflict
		}
	case "reboot_pending", "verifying":
		if next.State != old.State && next.State != "succeeded" && next.State != "detection_failed" {
			return false, fault.Conflict
		}
	default:
		return false, fault.Conflict
	}
	return true, nil
}
func (a *App) routesProjectInstallerObservations(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	const path = "/api/projects/{id}/plans/{planId}/windows-installer-observations"
	service := projectrelease.New(a.db)
	for _, method := range []string{"GET", "POST"} {
		h(method+" "+path, func(w http.ResponseWriter, r *http.Request) error {
			actor, e := a.require(r, "project.manage")
			if e != nil {
				return e
			}
			project, plan := r.PathValue("id"), r.PathValue("planId")
			var j installerJournal
			if r.Method == "POST" {
				// A verified removal must explicitly report a null detected version.
				// Older observations may omit this field when detection was unavailable.
				input := struct {
					*installerJournal
					Detected json.RawMessage `json:"detectedVersion"`
				}{installerJournal: &j}
				if e = decode(w, r, &input); e != nil {
					return e
				}
				if input.Detected != nil {
					if json.Unmarshal(input.Detected, &j.Detected) != nil {
						return problem(400, "invalid_body", "请求格式或字段无效")
					}
				} else if j.AbsenceConfirmed {
					return fault.Invalid
				}
				if e = j.validate(time.Now().UTC()); e != nil {
					return e
				}
			}
			auth := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r)))
			var result any
			e = a.db.Within(r.Context(), func(c context.Context) error {
				if !projectrelease.ValidID(project) || !projectrelease.ValidID(plan) {
					return fault.Invalid
				}
				if r.Method == "POST" {
					var locked string
					if e := a.db.Row(c, `SELECT id FROM release_projects WHERE id=$1 FOR UPDATE`, project).Scan(&locked); e != nil {
						return e
					}
				}
				d, e := service.ReleasePlan(c, actor.ID, project, plan)
				if e != nil {
					return e
				}
				if d.Snapshot.Unit.TargetOS != "windows" || !slices.Contains([]string{"files", "desktop"}, d.Snapshot.Unit.Mode) || len(d.Snapshot.Variables) > 0 {
					return fault.Conflict
				}
				for _, t := range d.Snapshot.Targets {
					if e = auth(c, actor.ID, t.AssetID); e != nil {
						return e
					}
				}
				if r.Method == "GET" {
					access, e := service.EnvironmentAccess(c, actor.ID, project, d.Snapshot.Environment.ID)
					if e != nil {
						return e
					}
					rows, e := a.db.Rows(c, `SELECT o.id,o.version,o.imported_at,o.journal FROM release_installer_observations o JOIN release_installer_definitions d ON d.digest=o.definition_sha256 WHERE d.project_id=$1 AND d.plan_id=$2 ORDER BY o.imported_at DESC,o.id LIMIT 100`, project, plan)
					if e != nil {
						return e
					}
					defer rows.Close()
					items := []installerObservation{}
					for rows.Next() {
						var v installerObservation
						var raw []byte
						if e = rows.Scan(&v.ID, &v.Version, &v.ImportedAt, &raw); e != nil {
							return e
						}
						if e = json.Unmarshal(raw, &v.Journal); e != nil {
							return e
						}
						v.Source = "operator_import"
						items = append(items, v)
					}
					result = map[string]any{"items": items, "canImport": access.Deploy, "supportsManualHandoff": true, "supportsManualUninstall": true}
					return rows.Err()
				}
				if d.ID != j.PlanID || d.SnapshotSHA256 != j.Snapshot || d.Snapshot.Artifact.SHA256 != j.Artifact {
					return fault.Conflict
				}
				if e = service.AuthorizeEnvironment(c, actor.ID, project, d.Snapshot.Environment.ID, "deploy"); e != nil {
					return e
				}
				var review string
				var created, expires, now time.Time
				e = a.db.Row(c, `SELECT COALESCE(review_id::text,''),created_at,expires_at,clock_timestamp() FROM release_installer_definitions WHERE digest=$1 AND project_id=$2 AND plan_id=$3 AND asset_id=$4 AND actor_id=$5 FOR UPDATE`, j.Definition, project, plan, j.AssetID, actor.ID).Scan(&review, &created, &expires, &now)
				if errors.Is(e, pgx.ErrNoRows) {
					return fault.Conflict
				}
				if e != nil {
					return e
				}
				if j.UpdatedAt.Before(created.Add(-5 * time.Minute)) {
					return fault.Invalid
				}
				var v installerObservation
				var raw []byte
				e = a.db.Row(c, `SELECT id,version,imported_at,journal FROM release_installer_observations WHERE definition_sha256=$1 AND product=$2 AND scope=$3 AND action=$4 FOR UPDATE`, j.Definition, j.Product, j.Scope, j.Action).Scan(&v.ID, &v.Version, &v.ImportedAt, &raw)
				existing := e == nil
				if !existing && !errors.Is(e, pgx.ErrNoRows) {
					return e
				}
				previous := ""
				body, e := json.Marshal(j)
				if e != nil {
					return e
				}
				if existing {
					// An expired approval can account for a previously registered local run.
					// Recheck the operator, original approver and asset permissions before every import.
					if review != "" {
						var reviewer string
						e = a.db.Row(c, `SELECT reviewer_id FROM release_plan_reviews WHERE id=$1 AND plan_id=$2 AND project_id=$3 AND requester_id=$4 AND snapshot_sha256=$5 AND state='approved'`, review, plan, project, actor.ID, j.Snapshot).Scan(&reviewer)
						if e != nil {
							return e
						}
						if e = service.AuthorizeEnvironment(c, reviewer, project, d.Snapshot.Environment.ID, "approve"); e != nil {
							return e
						}
						for _, t := range d.Snapshot.Targets {
							if e = auth(c, reviewer, t.AssetID); e != nil {
								return e
							}
						}
					}
					var old installerJournal
					if e = json.Unmarshal(raw, &old); e != nil {
						return e
					}
					v.Source = "operator_import"
					v.Journal = old
					changed, e := journalTransition(old, j)
					if e != nil {
						return e
					}
					if !changed {
						result = v
						return nil
					}
					previous = old.State
					e = a.db.Row(c, `UPDATE release_installer_observations SET journal=$2,version=version+1,imported_at=clock_timestamp() WHERE id=$1 RETURNING version,imported_at`, v.ID, body).Scan(&v.Version, &v.ImportedAt)
					if e != nil {
						return e
					}
				} else {
					if !now.Before(expires) || j.State == "manual_verified" || j.State == "manual_cancelled" {
						return fault.Conflict
					}
					if e = service.ValidatePlanReview(c, actor.ID, project, plan, review, auth); e != nil {
						return e
					}
					e = a.db.Row(c, `INSERT INTO release_installer_observations(definition_sha256,product,scope,action,journal) VALUES($1,$2,$3,$4,$5) RETURNING id,version,imported_at`, j.Definition, j.Product, j.Scope, j.Action, body).Scan(&v.ID, &v.Version, &v.ImportedAt)
					if e != nil {
						return e
					}
				}
				v.Source = "operator_import"
				v.Journal = j
				if e = a.recordDesktopBatchInstaller(c, plan, j, created, v.ID); e != nil {
					return e
				}
				result = v
				return a.audit.Detail(c, actor.ID, "project.windows-installer.observed", requestID(r), sourceIP(r), map[string]string{"projectId": project, "planId": plan, "assetId": j.AssetID, "observationId": v.ID, "source": v.Source, "previous": previous, "state": j.State})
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
