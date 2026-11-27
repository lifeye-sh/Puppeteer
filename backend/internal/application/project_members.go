package application

import (
	"context"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"strconv"
	"strings"
)

func (a *App) routesProjectMembers(h func(string, func(http.ResponseWriter, *http.Request) error)) {
	service := projectrelease.New(a.db)
	h("GET /api/projects/{id}/members", func(w http.ResponseWriter, r *http.Request) error {
		u, err := a.require(r, "project.manage")
		if err != nil {
			return err
		}
		var out projectrelease.Members
		err = a.db.Within(r.Context(), func(c context.Context) error {
			var e error
			out, e = service.Members(c, u.ID, r.PathValue("id"))
			return e
		})
		if err != nil {
			return err
		}
		writeJSON(w, 200, out)
		return nil
	})
	for _, method := range []string{"POST", "PUT", "DELETE"} {
		path := " /api/projects/{id}/members"
		if method != "POST" {
			path += "/{userId}"
		}
		h(method+path, func(w http.ResponseWriter, r *http.Request) error {
			actor, err := a.require(r, "project.manage")
			if err != nil {
				return err
			}
			type change struct {
				Role    string `json:"role"`
				Version int64  `json:"version"`
			}
			var in change
			var username string
			switch r.Method {
			case "POST":
				var create struct {
					change
					Username string `json:"username"`
				}
				if err = decode(w, r, &create); err != nil {
					return err
				}
				in = create.change
				username = strings.TrimSpace(create.Username)
				if username == "" || len(username) > 255 {
					return fault.Invalid
				}
			case "PUT":
				if err = decode(w, r, &in); err != nil {
					return err
				}
			case "DELETE":
				in.Version, err = strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
				if err != nil {
					return fault.Invalid
				}
			}
			if r.Method != "DELETE" && in.Role != "maintainer" && in.Role != "viewer" {
				return fault.Invalid
			}
			userID := r.PathValue("userId")
			err = a.db.Within(r.Context(), func(ctx context.Context) error {
				// Check the owner before looking up any username; no directory enumeration endpoint.
				if _, e := service.MemberOwner(ctx, actor.ID, r.PathValue("id"), in.Version, r.Method == "DELETE"); e != nil {
					return e
				}
				if r.Method == "POST" {
					user, e := a.identity.FindByName(ctx, username)
					if e != nil {
						return e
					}
					subject, e := a.identity.Subject(ctx, user.ID)
					if e != nil {
						return e
					}
					if !subject.Enabled {
						return fault.Invalid
					}
					userID = user.ID
				}
				if e := service.ChangeMember(ctx, actor.ID, r.PathValue("id"), userID, in.Role, in.Version, r.Method == "POST"); e != nil {
					return e
				}
				action := map[string]string{"POST": "added", "PUT": "updated", "DELETE": "removed"}[r.Method]
				return a.audit.Detail(ctx, actor.ID, "project.members."+action, requestID(r), sourceIP(r), map[string]string{"projectId": r.PathValue("id"), "userId": userID, "role": in.Role})
			})
			if err != nil {
				return err
			}
			if r.Method == "DELETE" {
				w.WriteHeader(204)
			} else {
				writeJSON(w, 200, map[string]string{"userId": userID})
			}
			return nil
		})
	}
}
