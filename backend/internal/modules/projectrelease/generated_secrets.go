package projectrelease

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/platform/fault"
)

type GenerateSecretInput struct {
	Name           string `json:"name"`
	Purpose        string `json:"purpose"`
	Version        int64  `json:"version"`
	IdempotencyKey string `json:"idempotencyKey"`
}

type GeneratedSecret struct {
	Secret   ProjectSecret `json:"secret"`
	Replayed bool          `json:"replayed"`
	Value    string        `json:"value,omitempty"`
}

type SecretReference struct {
	Kind    string `json:"kind"`
	Label   string `json:"label"`
	Version int64  `json:"version"`
}

func (s *Service) SecretReferences(ctx context.Context, actor, projectID, id string) ([]SecretReference, error) {
	p, err := s.access(ctx, actor, projectID, false)
	if err != nil {
		return nil, err
	}
	if p.AccessRole != "owner" {
		return nil, fault.Denied
	}
	if !ValidID(id) {
		return nil, fault.Invalid
	}
	var exists bool
	if err = s.db.Row(ctx, "SELECT EXISTS(SELECT 1 FROM release_project_secrets WHERE project_id=$1 AND id=$2)", projectID, id).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, pgx.ErrNoRows
	}
	rows, err := s.db.Rows(ctx, `SELECT 'environment' AS kind,e.name||' / '||v.name AS label,v.secret_version AS version
		FROM release_environment_variables v JOIN release_environments e ON e.id=v.environment_id AND e.project_id=v.project_id
		WHERE v.project_id=$1 AND v.secret_id=$2
		UNION ALL SELECT 'source',name,secret_version FROM release_sources WHERE project_id=$1 AND secret_id=$2
		UNION ALL SELECT 'webhook',name,secret_version FROM release_plan_hooks WHERE project_id=$1 AND secret_id=$2
		UNION ALL SELECT 'plan',p.name,r.secret_version FROM release_plan_secret_refs r
		JOIN release_plans p ON p.id=r.plan_id AND p.project_id=r.project_id
		WHERE r.project_id=$1 AND r.secret_id=$2 ORDER BY kind,label,version`, projectID, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []SecretReference{}
	for rows.Next() {
		var ref SecretReference
		if err = rows.Scan(&ref.Kind, &ref.Label, &ref.Version); err != nil {
			return nil, err
		}
		items = append(items, ref)
	}
	return items, rows.Err()
}

func (s *Service) GenerateSecret(ctx context.Context, actor, projectID, id string, in GenerateSecretInput, key []byte) (GeneratedSecret, error) {
	var result GeneratedSecret
	if err := s.secretOwner(ctx, actor, projectID); err != nil {
		return result, err
	}
	if !ValidID(in.IdempotencyKey) || (in.Purpose != "internal" && in.Purpose != "webhook") {
		return result, fault.Invalid
	}
	if id == "" {
		if !variableName.MatchString(in.Name) || in.Version != 0 {
			return result, fault.Invalid
		}
	} else if !ValidID(id) || in.Name != "" || in.Version < 1 || in.Version > 100 {
		return result, fault.Invalid
	}

	// Never reopen the sealed value on retry. A tombstone rejects replay even
	// after the original key has been deleted or a different key reused its name.
	var previous ProjectSecret
	err := s.db.Row(ctx, `SELECT r.secret_id,r.version,COALESCE(s.name,''),COALESCE(s.purpose,'')
		FROM release_secret_generation_requests r LEFT JOIN release_project_secrets s
		ON s.id=r.secret_id AND s.project_id=r.project_id
		WHERE r.project_id=$1 AND r.request_id=$2`, projectID, in.IdempotencyKey).
		Scan(&previous.ID, &previous.Version, &previous.Name, &previous.Purpose)
	if err == nil {
		if previous.Purpose != in.Purpose || previous.Version != in.Version+1 ||
			(id == "" && previous.Name != in.Name) || (id != "" && !strings.EqualFold(id, previous.ID)) {
			return result, fault.Conflict
		}
		previous.Versions = secretVersions(previous.Version)
		return GeneratedSecret{Secret: previous, Replayed: true}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return result, err
	}

	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return result, err
	}
	value := base64.RawURLEncoding.AppendEncode(nil, random[:])
	clear(random[:])
	defer clear(value)
	result.Secret, err = s.persistSecret(ctx, projectID, id, in.Name, in.Version, in.Purpose, value, key)
	if err != nil {
		return GeneratedSecret{}, err
	}
	if _, err := s.db.Exec(ctx, `INSERT INTO release_secret_generation_requests(project_id,request_id,secret_id,version)
		VALUES($1,$2,$3,$4)`, projectID, in.IdempotencyKey, result.Secret.ID, result.Secret.Version); err != nil {
		return GeneratedSecret{}, err
	}
	if in.Purpose == "webhook" {
		result.Value = string(value)
	}
	return result, nil
}
