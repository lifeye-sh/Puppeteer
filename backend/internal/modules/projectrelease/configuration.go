package projectrelease

import (
	"context"
	"encoding/json"
	"puppeteer/backend/internal/platform/fault"
	"time"
)

type ComponentInput struct {
	ProjectInput
	Kind    string `json:"kind"`
	Runtime string `json:"runtime"`
}
type EnvironmentInput struct {
	ProjectInput
	Tier string `json:"tier"`
}
type UnitInput struct {
	ProjectInput
	ComponentID   string `json:"componentId"`
	EnvironmentID string `json:"environmentId"`
	TargetOS      string `json:"targetOS"`
	TargetArch    string `json:"targetArch"`
	Mode          string `json:"mode"`
}
type Component struct {
	ComponentInput
	ID        string    `json:"id"`
	ProjectID string    `json:"projectId"`
	UpdatedAt time.Time `json:"updatedAt"`
}
type Environment struct {
	EnvironmentInput
	Policy    *EnvironmentPolicy `json:"policy,omitempty"`
	ID        string             `json:"id"`
	ProjectID string             `json:"projectId"`
	UpdatedAt time.Time          `json:"updatedAt"`
}
type Unit struct {
	UnitInput
	RuntimeConfigured bool      `json:"runtimeConfigured"`
	ArtifactID        string    `json:"artifactId"`
	ID                string    `json:"id"`
	ProjectID         string    `json:"projectId"`
	UpdatedAt         time.Time `json:"updatedAt"`
}
type Configuration struct {
	Project      Project       `json:"project"`
	Components   []Component   `json:"components"`
	Environments []Environment `json:"environments"`
	Units        []Unit        `json:"units"`
}

const componentColumns = `id,project_id,slug,name,description,version,kind,runtime,updated_at`
const environmentColumns = `id,project_id,slug,name,description,version,tier,updated_at,access_policy`
const unitColumns = `id,project_id,slug,name,description,version,component_id,environment_id,target_os,target_arch,mode,updated_at,(runtime_config IS NOT NULL),coalesce(artifact_id::text,'')`

func scanComponent(row scanner) (Component, error) {
	var v Component
	err := row.Scan(&v.ID, &v.ProjectID, &v.Slug, &v.Name, &v.Description, &v.Version, &v.Kind, &v.Runtime, &v.UpdatedAt)
	return v, err
}
func scanEnvironment(row scanner) (Environment, error) {
	var v Environment
	var raw []byte
	err := row.Scan(&v.ID, &v.ProjectID, &v.Slug, &v.Name, &v.Description, &v.Version, &v.Tier, &v.UpdatedAt, &raw)
	if err == nil && len(raw) > 0 {
		err = json.Unmarshal(raw, &v.Policy)
	}
	return v, err
}
func scanUnit(row scanner) (Unit, error) {
	var v Unit
	err := row.Scan(&v.ID, &v.ProjectID, &v.Slug, &v.Name, &v.Description, &v.Version, &v.ComponentID, &v.EnvironmentID, &v.TargetOS, &v.TargetArch, &v.Mode, &v.UpdatedAt, &v.RuntimeConfigured, &v.ArtifactID)
	return v, err
}

// The application supplies the transaction. SHARE makes the aggregate coherent with all
// configuration writers, which lock the project before modifying any child record.
func (s *Service) Configuration(ctx context.Context, actor, projectID string) (Configuration, error) {
	out := Configuration{Components: []Component{}, Environments: []Environment{}, Units: []Unit{}}
	if !ValidID(projectID) {
		return out, fault.Invalid
	}
	if !s.db.InTransaction(ctx) {
		return out, fault.Conflict
	}
	project, err := s.access(ctx, actor, projectID, false)
	if err != nil {
		return out, err
	}
	out.Project = project
	rows, err := s.db.Rows(ctx, `SELECT `+componentColumns+` FROM release_components WHERE project_id=$1 ORDER BY slug,id`, projectID)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		v, e := scanComponent(rows)
		if e != nil {
			rows.Close()
			return out, e
		}
		out.Components = append(out.Components, v)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	rows, err = s.db.Rows(ctx, `SELECT `+environmentColumns+` FROM release_environments WHERE project_id=$1 ORDER BY slug,id`, projectID)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		v, e := scanEnvironment(rows)
		if e != nil {
			rows.Close()
			return out, e
		}
		out.Environments = append(out.Environments, v)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	out.Units, err = s.units(ctx, projectID)
	return out, err
}
func (s *Service) units(ctx context.Context, projectID string) ([]Unit, error) {
	out := []Unit{}
	rows, err := s.db.Rows(ctx, `SELECT `+unitColumns+` FROM release_units WHERE project_id=$1 ORDER BY slug,id`, projectID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		v, e := scanUnit(rows)
		if e != nil {
			return out, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (s *Service) editConfiguration(ctx context.Context, actor, projectID string) error {
	if !ValidID(projectID) {
		return fault.Invalid
	}
	project, err := s.lock(ctx, actor, projectID)
	if err != nil {
		return err
	}
	if project.Archived {
		return fault.Conflict
	}
	return nil
}
func (s *Service) touchProject(ctx context.Context, projectID string) error {
	_, err := s.db.Exec(ctx, `UPDATE release_projects SET version=version+1,updated_at=now() WHERE id=$1`, projectID)
	return err
}
func (s *Service) component(ctx context.Context, projectID, id string) (Component, error) {
	return scanComponent(s.db.Row(ctx, `SELECT `+componentColumns+` FROM release_components WHERE project_id=$1 AND id=$2`, projectID, id))
}
func (s *Service) environment(ctx context.Context, projectID, id string) (Environment, error) {
	return scanEnvironment(s.db.Row(ctx, `SELECT `+environmentColumns+` FROM release_environments WHERE project_id=$1 AND id=$2`, projectID, id))
}

func (s *Service) SaveComponent(ctx context.Context, actor, projectID, id string, in ComponentInput) (Component, error) {
	if err := s.editConfiguration(ctx, actor, projectID); err != nil {
		return Component{}, err
	}
	if err := ValidateComponent(&in); err != nil {
		return Component{}, err
	}
	var out Component
	var err error
	if id == "" {
		out, err = scanComponent(s.db.Row(ctx, `INSERT INTO release_components(project_id,slug,name,description,kind,runtime) VALUES($1,$2,$3,$4,$5,$6) RETURNING `+componentColumns, projectID, in.Slug, in.Name, in.Description, in.Kind, in.Runtime))
	} else {
		if !ValidID(id) || in.Version < 1 {
			return out, fault.Invalid
		}
		existing, e := s.component(ctx, projectID, id)
		if e != nil {
			return out, e
		}
		if existing.Version != in.Version {
			return out, fault.Conflict
		}
		units, e := s.units(ctx, projectID)
		if e != nil {
			return out, e
		}
		for _, unit := range units {
			if unit.ComponentID == id {
				if e := s.AuthorizeEnvironment(ctx, actor, projectID, unit.EnvironmentID, "configure"); e != nil {
					return out, e
				}
				if (unit.RuntimeConfigured || unit.ArtifactID != "") && (existing.Kind != in.Kind || existing.Runtime != in.Runtime) {
					return out, fault.Conflict
				}
				if ValidateUnit(&unit.UnitInput, Component{ComponentInput: in}) != nil {
					return out, fault.Conflict
				}
			}
		}
		out, err = scanComponent(s.db.Row(ctx, `UPDATE release_components SET slug=$3,name=$4,description=$5,kind=$6,runtime=$7,version=version+1,updated_at=now() WHERE project_id=$1 AND id=$2 RETURNING `+componentColumns, projectID, id, in.Slug, in.Name, in.Description, in.Kind, in.Runtime))
	}
	if err != nil {
		return out, err
	}
	return out, s.touchProject(ctx, projectID)
}
func (s *Service) SaveEnvironment(ctx context.Context, actor, projectID, id string, in EnvironmentInput) (Environment, error) {
	if err := s.editConfiguration(ctx, actor, projectID); err != nil {
		return Environment{}, err
	}
	if err := ValidateEnvironment(&in); err != nil {
		return Environment{}, err
	}
	if id != "" {
		if err := s.AuthorizeEnvironment(ctx, actor, projectID, id, "configure"); err != nil {
			return Environment{}, err
		}
	}
	var out Environment
	var err error
	if id == "" {
		out, err = scanEnvironment(s.db.Row(ctx, `INSERT INTO release_environments(project_id,slug,name,description,tier) VALUES($1,$2,$3,$4,$5) RETURNING `+environmentColumns, projectID, in.Slug, in.Name, in.Description, in.Tier))
	} else {
		if !ValidID(id) || in.Version < 1 {
			return out, fault.Invalid
		}
		existing, e := s.environment(ctx, projectID, id)
		if e != nil {
			return out, e
		}
		if existing.Version != in.Version {
			return out, fault.Conflict
		}
		if existing.Tier != in.Tier {
			p, e := s.access(ctx, actor, projectID, true)
			if e != nil {
				return out, e
			}
			if p.AccessRole != "owner" {
				return out, fault.Denied
			}
		}
		out, err = scanEnvironment(s.db.Row(ctx, `UPDATE release_environments SET slug=$3,name=$4,description=$5,tier=$6,version=version+1,updated_at=now() WHERE project_id=$1 AND id=$2 RETURNING `+environmentColumns, projectID, id, in.Slug, in.Name, in.Description, in.Tier))
	}
	if err != nil {
		return out, err
	}
	return out, s.touchProject(ctx, projectID)
}
func (s *Service) SaveUnit(ctx context.Context, actor, projectID, id string, in UnitInput) (Unit, error) {
	if err := s.editConfiguration(ctx, actor, projectID); err != nil {
		return Unit{}, err
	}
	if !ValidID(in.ComponentID) || !ValidID(in.EnvironmentID) {
		return Unit{}, fault.Invalid
	}
	if err := s.AuthorizeEnvironment(ctx, actor, projectID, in.EnvironmentID, "configure"); err != nil {
		return Unit{}, err
	}
	component, err := s.component(ctx, projectID, in.ComponentID)
	if err != nil {
		return Unit{}, err
	}
	if _, err = s.environment(ctx, projectID, in.EnvironmentID); err != nil {
		return Unit{}, err
	}
	if err = ValidateUnit(&in, component); err != nil {
		return Unit{}, err
	}
	var out Unit
	if id == "" {
		out, err = scanUnit(s.db.Row(ctx, `INSERT INTO release_units(project_id,slug,name,description,component_id,environment_id,target_os,target_arch,mode) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING `+unitColumns, projectID, in.Slug, in.Name, in.Description, in.ComponentID, in.EnvironmentID, in.TargetOS, in.TargetArch, in.Mode))
	} else {
		if !ValidID(id) || in.Version < 1 {
			return out, fault.Invalid
		}
		existing, e := scanUnit(s.db.Row(ctx, `SELECT `+unitColumns+` FROM release_units WHERE project_id=$1 AND id=$2`, projectID, id))
		if e != nil {
			return out, e
		}
		if existing.Version != in.Version {
			return out, fault.Conflict
		}
		if (existing.RuntimeConfigured || existing.ArtifactID != "") && (existing.ComponentID != in.ComponentID || existing.EnvironmentID != in.EnvironmentID || existing.TargetOS != in.TargetOS || existing.TargetArch != in.TargetArch || existing.Mode != in.Mode) {
			return out, fault.Conflict
		}
		if e := s.AuthorizeEnvironment(ctx, actor, projectID, existing.EnvironmentID, "configure"); e != nil {
			return out, e
		}
		out, err = scanUnit(s.db.Row(ctx, `UPDATE release_units SET slug=$3,name=$4,description=$5,component_id=$6,environment_id=$7,target_os=$8,target_arch=$9,mode=$10,version=version+1,updated_at=now() WHERE project_id=$1 AND id=$2 RETURNING `+unitColumns, projectID, id, in.Slug, in.Name, in.Description, in.ComponentID, in.EnvironmentID, in.TargetOS, in.TargetArch, in.Mode))
	}
	if err != nil {
		return out, err
	}
	return out, s.touchProject(ctx, projectID)
}
func (s *Service) DeleteConfiguration(ctx context.Context, actor, projectID, kind, id string, version int64) error {
	if err := s.editConfiguration(ctx, actor, projectID); err != nil {
		return err
	}
	if !ValidID(id) || version < 1 {
		return fault.Invalid
	}
	table, ok := map[string]string{"components": "release_components", "environments": "release_environments", "units": "release_units"}[kind]
	if !ok {
		return fault.Invalid
	}
	var current int64
	if err := s.db.Row(ctx, `SELECT version FROM `+table+` WHERE project_id=$1 AND id=$2`, projectID, id).Scan(&current); err != nil {
		return err
	}
	if current != version {
		return fault.Conflict
	}
	if kind == "environments" {
		if err := s.AuthorizeEnvironment(ctx, actor, projectID, id, "configure"); err != nil {
			return err
		}
	}
	if kind == "units" {
		unit, err := scanUnit(s.db.Row(ctx, `SELECT `+unitColumns+` FROM release_units WHERE project_id=$1 AND id=$2`, projectID, id))
		if err != nil {
			return err
		}
		if err = s.AuthorizeEnvironment(ctx, actor, projectID, unit.EnvironmentID, "configure"); err != nil {
			return err
		}
	}
	// Database foreign keys reject deleting a referenced component or environment.
	if _, err := s.db.Exec(ctx, `DELETE FROM `+table+` WHERE project_id=$1 AND id=$2`, projectID, id); err != nil {
		return err
	}
	return s.touchProject(ctx, projectID)
}
