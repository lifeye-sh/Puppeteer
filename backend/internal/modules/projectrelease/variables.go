package projectrelease

import (
	"context"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/secretbox"
	"regexp"
	"strings"
	"unicode/utf8"
)

var variableName = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,127}$`)

// Metadata is safe to list. Shared signing values have a separate creation response.
type ProjectSecret struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Purpose  string  `json:"purpose"`
	Version  int64   `json:"version"`
	Versions []int64 `json:"versions"`
}
type ProjectSecrets struct {
	Items              []ProjectSecret `json:"items"`
	CanEdit            bool            `json:"canEdit"`
	SupportsGeneration bool            `json:"supportsGeneration"`
}
type SecretInput struct {
	Name    string `json:"name"`
	Value   string `json:"value"`
	Version int64  `json:"version"`
	Purpose string `json:"purpose,omitempty"`
}
type EnvironmentVariable struct {
	Name          string  `json:"name"`
	Value         *string `json:"value,omitempty"`
	SecretID      string  `json:"secretId,omitempty"`
	SecretVersion int64   `json:"secretVersion,omitempty"`
}
type EnvironmentVariables struct {
	Items   []EnvironmentVariable `json:"items"`
	Version int64                 `json:"version"`
	CanEdit bool                  `json:"canEdit"`
}
type VariablesInput struct {
	Items   []EnvironmentVariable `json:"items"`
	Version int64                 `json:"version"`
}

func (s *Service) Secrets(ctx context.Context, actor, projectID string) (ProjectSecrets, error) {
	out := ProjectSecrets{Items: []ProjectSecret{}, SupportsGeneration: true}
	p, err := s.access(ctx, actor, projectID, false)
	if err != nil {
		return out, err
	}
	out.CanEdit = p.AccessRole == "owner" && !p.Archived
	rows, err := s.db.Rows(ctx, `SELECT s.id,s.name,s.purpose,s.version,array_agg(v.version ORDER BY v.version DESC) FROM release_project_secrets s JOIN release_project_secret_versions v ON v.secret_id=s.id AND v.project_id=s.project_id WHERE s.project_id=$1 GROUP BY s.id ORDER BY s.name`, projectID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var v ProjectSecret
		if err = rows.Scan(&v.ID, &v.Name, &v.Purpose, &v.Version, &v.Versions); err != nil {
			return out, err
		}
		out.Items = append(out.Items, v)
	}
	return out, rows.Err()
}
func (s *Service) secretOwner(ctx context.Context, actor, projectID string) error {
	p, err := s.access(ctx, actor, projectID, true)
	if err != nil {
		return err
	}
	if p.AccessRole != "owner" {
		return fault.Denied
	}
	if p.Archived {
		return fault.Conflict
	}
	return nil
}
func (s *Service) SaveSecret(ctx context.Context, actor, projectID, id string, in SecretInput, key []byte) (ProjectSecret, error) {
	var out ProjectSecret
	if err := s.secretOwner(ctx, actor, projectID); err != nil {
		return out, err
	}
	if in.Purpose != "" && (id != "" || in.Purpose != "external") || len(in.Value) == 0 || len(in.Value) > 16384 || !utf8.ValidString(in.Value) || strings.ContainsRune(in.Value, 0) {
		return out, fault.Invalid
	}
	if id == "" && in.Purpose == "" {
		in.Purpose = "legacy"
	}
	plain := []byte(in.Value)
	defer clear(plain)
	return s.persistSecret(ctx, projectID, id, in.Name, in.Version, in.Purpose, plain, key)
}

// Called under the project write lock and the same transaction as the audit event.
func (s *Service) persistSecret(ctx context.Context, projectID, id, name string, expected int64, purpose string, plain, key []byte) (ProjectSecret, error) {
	var out ProjectSecret
	projectID = strings.ToLower(projectID) // AAD uses canonical UUIDs, including uppercase URL input.
	if id == "" {
		if !variableName.MatchString(name) || expected != 0 {
			return out, fault.Invalid
		}
		var count int
		if err := s.db.Row(ctx, `SELECT count(*) FROM release_project_secrets WHERE project_id=$1`, projectID).Scan(&count); err != nil {
			return out, err
		}
		if count >= 100 {
			return out, fault.Conflict
		}
		if err := s.db.Row(ctx, `INSERT INTO release_project_secrets(project_id,name,purpose) VALUES($1,$2,$3) RETURNING id,name,purpose,version`, projectID, name, purpose).Scan(&out.ID, &out.Name, &out.Purpose, &out.Version); err != nil {
			return out, err
		}
	} else {
		if !ValidID(id) || expected < 1 || name != "" {
			return out, fault.Invalid
		}
		if err := s.db.Row(ctx, `SELECT id,name,purpose,version FROM release_project_secrets WHERE project_id=$1 AND id=$2`, projectID, id).Scan(&out.ID, &out.Name, &out.Purpose, &out.Version); err != nil {
			return out, err
		}
		manualRotation := purpose == "" && (out.Purpose == "external" || out.Purpose == "legacy")
		if out.Version != expected || out.Version >= 100 || purpose != out.Purpose && !manualRotation {
			return out, fault.Conflict
		}
		out.Version++
		if _, err := s.db.Exec(ctx, `UPDATE release_project_secrets SET version=$3,updated_at=now() WHERE project_id=$1 AND id=$2`, projectID, id, out.Version); err != nil {
			return out, err
		}
	}
	sealed, err := secretbox.Seal(key, plain, fmt.Sprintf("project-secret:%s:%s:%d", projectID, out.ID, out.Version))
	if err != nil {
		return out, err
	}
	if _, err = s.db.Exec(ctx, `INSERT INTO release_project_secret_versions(secret_id,project_id,version,sealed) VALUES($1,$2,$3,$4)`, out.ID, projectID, out.Version, sealed); err != nil {
		return out, err
	}
	out.Versions = secretVersions(out.Version)
	return out, s.touchProject(ctx, projectID)
}

func secretVersions(version int64) []int64 {
	versions := make([]int64, 0, version)
	for ; version > 0; version-- {
		versions = append(versions, version)
	}
	return versions
}

func (s *Service) checkSecretReference(ctx context.Context, project, id string, version int64, missing error, purposes ...string) error {
	var allowed bool
	err := s.db.Row(ctx, `SELECT s.purpose=ANY($4::text[]) FROM release_project_secret_versions v
		JOIN release_project_secrets s ON s.id=v.secret_id AND s.project_id=v.project_id
		WHERE v.project_id=$1 AND v.secret_id=$2 AND v.version=$3`, project, id, version, purposes).Scan(&allowed)
	if errors.Is(err, pgx.ErrNoRows) {
		return missing
	}
	if err == nil && !allowed {
		return fault.Invalid
	}
	return err
}
func (s *Service) DeleteSecret(ctx context.Context, actor, projectID, id string, version int64) error {
	if err := s.secretOwner(ctx, actor, projectID); err != nil {
		return err
	}
	if !ValidID(id) || version < 1 {
		return fault.Invalid
	}
	var current int64
	if err := s.db.Row(ctx, `SELECT version FROM release_project_secrets WHERE project_id=$1 AND id=$2`, projectID, id).Scan(&current); err != nil {
		return err
	}
	if current != version {
		return fault.Conflict
	}
	if _, err := s.db.Exec(ctx, `DELETE FROM release_project_secrets WHERE project_id=$1 AND id=$2`, projectID, id); err != nil {
		return err
	}
	return s.touchProject(ctx, projectID)
}
func (s *Service) Variables(ctx context.Context, actor, projectID, environmentID string) (EnvironmentVariables, error) {
	out := EnvironmentVariables{Items: []EnvironmentVariable{}}
	p, err := s.access(ctx, actor, projectID, false)
	if err != nil {
		return out, err
	}
	if !ValidID(environmentID) {
		return out, fault.Invalid
	}
	env, err := s.environment(ctx, projectID, environmentID)
	if err != nil {
		return out, err
	}
	out.Version = env.Version
	out.CanEdit = environmentAllowed(p, env, actor, "configure")
	rows, err := s.db.Rows(ctx, `SELECT name,value,coalesce(secret_id::text,''),coalesce(secret_version,0) FROM release_environment_variables WHERE project_id=$1 AND environment_id=$2 ORDER BY name`, projectID, environmentID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var v EnvironmentVariable
		if err = rows.Scan(&v.Name, &v.Value, &v.SecretID, &v.SecretVersion); err != nil {
			return out, err
		}
		out.Items = append(out.Items, v)
	}
	return out, rows.Err()
}
func ValidateVariables(in VariablesInput) error {
	if in.Version < 1 || in.Items == nil || len(in.Items) > 100 {
		return fault.Invalid
	}
	names := map[string]bool{}
	for _, v := range in.Items {
		if !variableName.MatchString(v.Name) || names[v.Name] {
			return fault.Invalid
		}
		names[v.Name] = true
		if v.Value != nil {
			if v.SecretID != "" || v.SecretVersion != 0 || len(*v.Value) > 4096 || strings.ContainsRune(*v.Value, 0) || !utf8.ValidString(*v.Value) {
				return fault.Invalid
			}
		} else if !ValidID(v.SecretID) || v.SecretVersion < 1 {
			return fault.Invalid
		}
	}
	return nil
}
func (s *Service) SaveVariables(ctx context.Context, actor, projectID, environmentID string, in VariablesInput) error {
	if err := s.editConfiguration(ctx, actor, projectID); err != nil {
		return err
	}
	if !ValidID(environmentID) {
		return fault.Invalid
	}
	if err := s.AuthorizeEnvironment(ctx, actor, projectID, environmentID, "configure"); err != nil {
		return err
	}
	if err := ValidateVariables(in); err != nil {
		return err
	}
	env, err := s.environment(ctx, projectID, environmentID)
	if err != nil {
		return err
	}
	if env.Version != in.Version {
		return fault.Conflict
	}
	// Verify all references before replacing; composite FK also protects direct SQL.
	for _, v := range in.Items {
		if v.SecretID != "" {
			if err = s.checkSecretReference(ctx, projectID, v.SecretID, v.SecretVersion, fault.Invalid, "internal", "legacy", "external"); err != nil {
				return err
			}
		}
	}
	if _, err = s.db.Exec(ctx, `DELETE FROM release_environment_variables WHERE project_id=$1 AND environment_id=$2`, projectID, environmentID); err != nil {
		return err
	}
	for _, v := range in.Items {
		if _, err = s.db.Exec(ctx, `INSERT INTO release_environment_variables(project_id,environment_id,name,value,secret_id,secret_version) VALUES($1,$2,$3,$4,NULLIF($5,'')::uuid,NULLIF($6,0))`, projectID, environmentID, v.Name, v.Value, v.SecretID, v.SecretVersion); err != nil {
			return err
		}
	}
	if _, err = s.db.Exec(ctx, `UPDATE release_environments SET version=version+1,updated_at=now() WHERE project_id=$1 AND id=$2`, projectID, environmentID); err != nil {
		return err
	}
	return s.touchProject(ctx, projectID)
}
