package application

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/modules/identity"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projecttaskoutput"
)

func (a *App) routesProjectTaskArchives(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	a.routesTaskBindings(h)
	const p = "/api/projects/{id}/plans/{planId}/task-archives"
	h("GET "+p, a.taskArchives)
	h("POST "+p, a.uploadTaskArchive)
	h("GET "+p+"/{runId}", a.taskArchiveByID)
	h("GET "+p+"/{runId}/streams", a.taskArchiveByID)
	h("DELETE "+p+"/{runId}", a.taskArchiveByID)
}

func (a *App) taskArchiveAccess(ctx context.Context, r *http.Request, user *identity.User) (projectrelease.ReleasePlanDetail, error) {
	svc := projectrelease.New(a.db)
	project, planID := r.PathValue("id"), r.PathValue("planId")
	plan, err := svc.OperatingPlan(ctx, user.ID, project, planID, r.Method != http.MethodGet)
	if err != nil {
		return plan, err
	}
	view, err := a.projectPlanView(ctx, user, sourceIP(r), plan)
	if err != nil {
		return plan, err
	}
	if view.SnapshotRedacted {
		return plan, fault.Denied
	}
	if plan.Snapshot.Unit.Mode != "task" || plan.Snapshot.Runtime == nil || plan.Snapshot.Runtime.TaskResult == nil {
		return plan, fault.Conflict
	}
	return plan, nil
}

type taskArchiveSummary struct {
	BindingID  string                    `json:"bindingId,omitempty"`
	Receipt    projecttaskoutput.Receipt `json:"receipt"`
	SHA256     string                    `json:"sha256"`
	Size       int64                     `json:"size"`
	UploadedBy string                    `json:"uploadedBy"`
	ArchivedAt time.Time                 `json:"archivedAt"`
}

func (a *App) taskArchives(w http.ResponseWriter, r *http.Request) error {
	user, err := a.require(r, "project.manage")
	if err != nil {
		return err
	}
	out := []taskArchiveSummary{}
	err = a.db.Within(r.Context(), func(ctx context.Context) error {
		plan, err := a.taskArchiveAccess(ctx, r, user)
		if err != nil {
			return err
		}
		rows, err := a.db.Rows(ctx, `SELECT receipt,sha256,octet_length(archive),uploaded_by,archived_at,coalesce(source_binding_id::text,'') FROM release_task_archives WHERE project_id=$1 AND plan_id=$2 ORDER BY archived_at DESC,run_id`, r.PathValue("id"), plan.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item taskArchiveSummary
			if err := rows.Scan(&item.Receipt, &item.SHA256, &item.Size, &item.UploadedBy, &item.ArchivedAt, &item.BindingID); err != nil {
				return err
			}
			out = append(out, item)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, out)
	return nil
}

func (a *App) uploadTaskArchive(w http.ResponseWriter, r *http.Request) error {
	user, err := a.require(r, "project.manage")
	if err != nil {
		return err
	}
	var plan projectrelease.ReleasePlanDetail
	err = a.db.Within(r.Context(), func(ctx context.Context) error {
		var e error
		plan, e = a.taskArchiveAccess(ctx, r, user)
		return e
	})
	if err != nil {
		return err
	}
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/zip" {
		return fault.Invalid
	}
	release, ok := a.tryHeavy()
	if !ok {
		return problem(429, "task_archive_busy", "任务归档处理繁忙，请稍后重试")
	}
	defer release()
	const size = projecttaskoutput.MaxArchiveBytes
	if r.ContentLength > size {
		return problem(413, "task_archive_size", "结果包不能超过 17 MiB")
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, size))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return problem(413, "task_archive_size", "结果包不能超过 17 MiB")
		}
		return fault.Invalid
	}
	receipt, err := projecttaskoutput.InspectArchive(r.Context(), data, plan.ID, plan.SnapshotSHA256, *plan.Snapshot.Runtime.TaskResult)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	project := r.PathValue("id")
	err = a.db.Within(r.Context(), func(ctx context.Context) error {
		live, err := a.taskArchiveAccess(ctx, r, user)
		if err != nil {
			return err
		}
		if live.SnapshotSHA256 != receipt.SnapshotSHA256 {
			return fault.Conflict
		}
		return a.storeTaskArchive(ctx, r, project, plan, user, receipt, digest, data, "")
	})
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]string{"runId": receipt.RunID, "sha256": digest})
	return nil
}

func (a *App) taskArchiveByID(w http.ResponseWriter, r *http.Request) error {
	user, err := a.require(r, "project.manage")
	if err != nil {
		return err
	}
	project, run := r.PathValue("id"), r.PathValue("runId")
	if !projectrelease.ValidID(run) {
		return fault.Invalid
	}
	if r.Method == "GET" {
		release, ok := a.tryHeavy()
		if !ok {
			return problem(429, "task_archive_busy", "任务归档繁忙，请稍后重试")
		}
		defer release()
	}
	var data []byte
	err = a.db.Within(r.Context(), func(ctx context.Context) error {
		plan, err := a.taskArchiveAccess(ctx, r, user)
		if err != nil {
			return err
		}
		if r.Method == http.MethodDelete {
			tag, e := a.db.Exec(ctx, `DELETE FROM release_task_archives WHERE project_id=$1 AND plan_id=$2 AND run_id=$3`, project, plan.ID, run)
			if e != nil {
				return e
			}
			if tag.RowsAffected() == 0 {
				return pgx.ErrNoRows
			}
			return a.audit.Detail(ctx, user.ID, "project.task-archives.delete", requestID(r), sourceIP(r), map[string]string{"projectId": project, "planId": plan.ID, "runId": run})
		}
		err = a.db.Row(ctx, `SELECT archive FROM release_task_archives WHERE project_id=$1 AND plan_id=$2 AND run_id=$3`, project, plan.ID, run).Scan(&data)
		if errors.Is(err, pgx.ErrNoRows) {
			return pgx.ErrNoRows
		}
		return err
	})
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodDelete {
		w.WriteHeader(204)
		return nil
	}
	if strings.HasSuffix(r.Pattern, "/streams") {
		z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return err
		}
		streams := map[string]string{}
		for _, file := range z.File {
			if file.Name != "stdout.log" && file.Name != "stderr.log" {
				continue
			}
			reader, err := file.Open()
			if err != nil {
				return err
			}
			raw, err := io.ReadAll(io.LimitReader(reader, projecttaskoutput.MaxStreamBytes+1))
			reader.Close()
			if err != nil {
				return err
			}
			if len(raw) > projecttaskoutput.MaxStreamBytes {
				return fault.Conflict
			}
			streams[strings.TrimSuffix(file.Name, ".log")] = strings.Map(func(r rune) rune {
				if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
					return '\uFFFD'
				}
				return r
			}, string(raw))
		}
		writeJSON(w, 200, streams)
		return nil
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", `attachment; filename="task-`+run+`.zip"`)
	_, err = w.Write(data)
	return err
}

func (a *App) storeTaskArchive(ctx context.Context, r *http.Request, project string, plan projectrelease.ReleasePlanDetail, user *identity.User, receipt projecttaskoutput.Receipt, digest string, data []byte, binding string) error {
	raw, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	var old, source string
	err = a.db.Row(ctx, `SELECT sha256,coalesce(source_binding_id::text,'') FROM release_task_archives WHERE plan_id=$1 AND run_id=$2`, plan.ID, receipt.RunID).Scan(&old, &source)
	if err == nil {
		if old != digest || binding != source {
			return fault.Conflict
		}
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if binding == "" {
		var assigned bool
		if err = a.db.Row(ctx, `SELECT EXISTS(SELECT 1 FROM release_task_occurrences WHERE run_id=$1)`, receipt.RunID).Scan(&assigned); err != nil {
			return err
		}
		if assigned {
			return fault.Conflict
		}
	}
	var count int
	var used int64
	if err = a.db.Row(ctx, `SELECT count(*),COALESCE(sum(octet_length(archive)),0) FROM release_task_archives WHERE project_id=$1`, project).Scan(&count, &used); err != nil {
		return err
	}
	if count >= 100 || used+int64(len(data)) > 128<<20 {
		return problem(409, "task_archive_quota", "项目最多可保留 100 份、共 128 MiB 任务结果，请清理历史归档")
	}
	if _, err = a.db.Exec(ctx, `INSERT INTO release_task_archives(project_id,plan_id,run_id,uploaded_by,receipt,sha256,archive,source_binding_id) VALUES($1,$2,$3,$4,$5,$6,$7,NULLIF($8,'')::uuid)`, project, plan.ID, receipt.RunID, user.ID, raw, digest, data, binding); err != nil {
		return err
	}
	return a.audit.Detail(ctx, user.ID, "project.task-archives.upload", requestID(r), sourceIP(r), map[string]string{"projectId": project, "planId": plan.ID, "runId": receipt.RunID, "sha256": digest})
}
