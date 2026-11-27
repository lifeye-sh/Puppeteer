package application

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"strconv"
	"strings"
)

func (a *App) routesProjectArtifacts(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	service := projectrelease.New(a.db)
	h("PUT /api/projects/{id}/artifact-retention", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var in struct {
			Version int64 `json:"version"`
			Keep *int `json:"keepCount"`
		}
		if err = decode(w, r, &in); err != nil {
			return err
		}
		if in.Keep == nil {
			return fault.Invalid
		}
		project := r.PathValue("id")
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			pruned, e := service.SetArtifactRetention(ctx, user.ID, project, in.Version, *in.Keep)
			if e != nil {
				return e
			}
			return a.audit.Detail(ctx, user.ID, "project.artifacts.retention", requestID(r), sourceIP(r), map[string]string{"projectId": project, "keepCount": strconv.Itoa(*in.Keep), "prunedIds": strings.Join(pruned,",")})
		})
		if err != nil {
			return err
		}
		w.WriteHeader(204)
		return nil
	})
	h("GET /api/projects/{id}/artifacts", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var out projectrelease.Artifacts
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			out, e = service.Artifacts(ctx, user.ID, r.PathValue("id"))
			return e
		})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, out)
		return nil
	})
	h("POST /api/projects/{id}/artifacts", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		projectID := r.PathValue("id")
		// Reject unauthorized uploads before allocating/parsing, then recheck at commit.
		if err = a.db.Within(r.Context(), func(ctx context.Context) error { return service.ArtifactWriteAccess(ctx, user.ID, projectID) }); err != nil {
			return err
		}
		release, ok := a.tryHeavy()
		if !ok {
			return problem(429, "artifact_busy", "制品处理繁忙，请稍后重试")
		}
		defer release()
		r.Body = http.MaxBytesReader(w, r.Body, projectrelease.MaxArtifact+(16<<10))
		reader, err := r.MultipartReader()
		if err != nil {
			return fault.Invalid
		}
		var in projectrelease.ArtifactInput
		var filename string
		var data []byte
		metadata, file := false, false
		for {
			part, e := reader.NextPart()
			if e == io.EOF {
				break
			}
			if e != nil {
				return fault.Invalid
			}
			switch part.FormName() {
			case "metadata":
				if metadata || part.FileName() != "" {
					part.Close()
					return fault.Invalid
				}
				metadata = true
				raw, e := io.ReadAll(io.LimitReader(part, 4097))
				if e != nil || len(raw) > 4096 {
					part.Close()
					return fault.Invalid
				}
				// A strict decoder rejects unrecognized metadata instead of silently trusting it.
				d := json.NewDecoder(bytes.NewReader(raw))
				d.DisallowUnknownFields()
				if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF {
					part.Close()
					return fault.Invalid
				}
			case "file":
				if file || !metadata {
					part.Close()
					return fault.Invalid
				}
				file = true
				// Preserve the submitted name for validation; Part.FileName silently strips paths.
				_, params, e := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
				if e != nil {
					part.Close()
					return fault.Invalid
				}
				filename = params["filename"]
				if e = projectrelease.ValidateArtifactInput(in, filename); e != nil {
					part.Close()
					return e
				}
				data, e = io.ReadAll(io.LimitReader(part, projectrelease.MaxArtifact+1))
				if e != nil || len(data) > projectrelease.MaxArtifact {
					part.Close()
					return problem(413, "artifact_too_large", "制品不能超过 32 MiB")
				}
			default:
				part.Close()
				return fault.Invalid
			}
			if err = part.Close(); err != nil {
				return fault.Invalid
			}
		}
		if !metadata || !file {
			return fault.Invalid
		}
		info, err := projectrelease.InspectArtifact(r.Context(), data)
		if err != nil {
			return err
		}
		if info.SHA256 != in.SHA256 {
			return problem(422, "artifact_digest_mismatch", "文件摘要不匹配，请重新选择文件并上传")
		}
		var out projectrelease.Artifact
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			out, e = service.CreateArtifact(ctx, user.ID, projectID, filename, in, data, info)
			if e != nil {
				return artifactPlatformProblem(e)
			}
			return a.audit.Detail(ctx, user.ID, "project.artifacts.uploaded", requestID(r), sourceIP(r), map[string]string{"projectId": projectID, "id": out.ID, "componentId": out.ComponentID, "sha256": out.SHA256, "size": strconv.FormatInt(out.Size, 10), "prunedIds": strings.Join(out.PrunedIDs,",")})
		})
		if err != nil {
			return err
		}
		writeJSON(w, 200, out)
		return nil
	})
	h("GET /api/projects/{id}/artifacts/{artifactId}/download", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		release, ok := a.tryHeavy()
		if !ok {
			return problem(429, "artifact_busy", "制品处理繁忙，请稍后重试")
		}
		defer release()
		var out projectrelease.Artifact
		var data []byte
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			var e error
			out, data, e = service.ArtifactData(ctx, user.ID, r.PathValue("id"), r.PathValue("artifactId"))
			if e != nil {
				return e
			}
			return a.audit.Detail(ctx, user.ID, "project.artifacts.downloaded", requestID(r), sourceIP(r), map[string]string{"projectId": r.PathValue("id"), "id": out.ID, "sha256": out.SHA256})
		})
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": out.Filename}))
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, err = w.Write(data)
		return err
	})
	h("DELETE /api/projects/{id}/artifacts/{artifactId}", func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		err = a.db.Within(r.Context(), func(ctx context.Context) error {
			if e := service.DeleteArtifact(ctx, user.ID, r.PathValue("id"), r.PathValue("artifactId")); e != nil {
				return e
			}
			return a.audit.Detail(ctx, user.ID, "project.artifacts.deleted", requestID(r), sourceIP(r), map[string]string{"projectId": r.PathValue("id"), "id": r.PathValue("artifactId")})
		})
		if err != nil {
			return err
		}
		w.WriteHeader(204)
		return nil
	})
}
