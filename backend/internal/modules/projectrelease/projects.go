// Package projectrelease owns application projects, independently of platform self-deployment.
package projectrelease

import (
	"context"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/postgres"
)

type Service struct{ db *postgres.DB }

func New(db *postgres.DB) *Service { return &Service{db: db} }

type Project struct {
	ID          string    `json:"id"`
	OwnerID     string    `json:"ownerId"`
	AccessRole  string    `json:"accessRole"`
	Slug        string    `json:"slug"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Archived    bool      `json:"archived"`
	Version     int64     `json:"version"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// Input deliberately excludes owner, archive state, and server-generated fields.
type ProjectInput struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     int64  `json:"version"`
}
type ProjectPage struct {
	Items []Project `json:"items"`
	Total int64     `json:"total"`
}

var slugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,62}$`)
var idPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func ValidID(id string) bool { return idPattern.MatchString(id) }

func ValidateProject(in *ProjectInput) error {
	in.Name = strings.TrimSpace(in.Name)
	in.Slug = strings.TrimSpace(in.Slug)
	if !slugPattern.MatchString(in.Slug) || in.Name == "" || utf8.RuneCountInString(in.Name) > 120 || utf8.RuneCountInString(in.Description) > 2000 {
		return fault.Invalid
	}
	for _, text := range []string{in.Name, in.Description} {
		if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
			return fault.Invalid
		}
	}
	return nil
}

const projectColumns = `id,owner_id,slug,name,description,archived,version,created_at,updated_at`

type scanner interface{ Scan(...any) error }

func scanProject(row scanner) (Project, error) {
	var p Project
	err := row.Scan(&p.ID, &p.OwnerID, &p.Slug, &p.Name, &p.Description, &p.Archived, &p.Version, &p.CreatedAt, &p.UpdatedAt)
	return p, err
}

func (s *Service) List(ctx context.Context, actor, status, search string, page int) (ProjectPage, error) {
	out := ProjectPage{Items: []Project{}}
	if page < 1 || page > 100000 || len(search) > 500 || strings.ContainsRune(search, 0) || !utf8.ValidString(search) || (status != "active" && status != "archived" && status != "all") {
		return out, fault.Invalid
	}
	const predicate = `(owner_id=$1::uuid OR EXISTS(SELECT 1 FROM release_project_members m WHERE m.project_id=release_projects.id AND m.user_id=$1)) AND ($2='all' OR archived=($2='archived')) AND (strpos(lower(name),lower($3))>0 OR strpos(lower(slug),lower($3))>0 OR strpos(lower(description),lower($3))>0)`
	if err := s.db.Row(ctx, `SELECT count(*) FROM release_projects WHERE `+predicate, actor, status, search).Scan(&out.Total); err != nil {
		return out, err
	}
	rows, err := s.db.Rows(ctx, `SELECT `+projectColumns+`,CASE WHEN owner_id=$1 THEN 'owner' ELSE (SELECT role FROM release_project_members m WHERE m.project_id=release_projects.id AND m.user_id=$1) END FROM release_projects WHERE `+predicate+` ORDER BY updated_at DESC,id LIMIT 30 OFFSET $4`, actor, status, search, (page-1)*30)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var p Project
		err := rows.Scan(&p.ID, &p.OwnerID, &p.Slug, &p.Name, &p.Description, &p.Archived, &p.Version, &p.CreatedAt, &p.UpdatedAt, &p.AccessRole)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, p)
	}
	return out, rows.Err()
}

// There is no administrator bypass: access requires ownership or explicit membership.
func (s *Service) Get(ctx context.Context, actor, id string) (Project, error) {
	if !ValidID(id) {
		return Project{}, fault.Invalid
	}
	if s.db.InTransaction(ctx) {
		return s.access(ctx, actor, id, false)
	}
	var p Project
	err := s.db.Within(ctx, func(c context.Context) error { var e error; p, e = s.access(c, actor, id, false); return e })
	return p, err
}
func (s *Service) Create(ctx context.Context, actor string, in ProjectInput) (Project, error) {
	if err := ValidateProject(&in); err != nil {
		return Project{}, err
	}
	p, err := scanProject(s.db.Row(ctx, `INSERT INTO release_projects(owner_id,slug,name,description) VALUES($1,$2,$3,$4) RETURNING `+projectColumns, actor, in.Slug, in.Name, in.Description))
	p.AccessRole = "owner"
	return p, err
}
func (s *Service) Update(ctx context.Context, actor, id string, in ProjectInput) (Project, error) {
	if !ValidID(id) || in.Version < 1 {
		return Project{}, fault.Invalid
	}
	if err := ValidateProject(&in); err != nil {
		return Project{}, err
	}
	// Check the current project role under its lock before comparing versions.
	p, err := s.lock(ctx, actor, id)
	if err != nil {
		return p, err
	}
	if p.Version != in.Version || p.Archived {
		return Project{}, fault.Conflict
	}
	out, err := scanProject(s.db.Row(ctx, `UPDATE release_projects SET slug=$2,name=$3,description=$4,version=version+1,updated_at=now() WHERE id=$1 RETURNING `+projectColumns, id, in.Slug, in.Name, in.Description))
	out.AccessRole = p.AccessRole
	return out, err
}
func (s *Service) SetArchived(ctx context.Context, actor, id string, version int64, archived bool) (Project, error) {
	if !ValidID(id) || version < 1 {
		return Project{}, fault.Invalid
	}
	p, err := s.lock(ctx, actor, id)
	if err != nil {
		return p, err
	}
	if p.Version != version {
		return Project{}, fault.Conflict
	}
	if p.AccessRole != "owner" {
		return Project{}, fault.Denied
	}
	out, err := scanProject(s.db.Row(ctx, `UPDATE release_projects SET archived=$3,version=version+1,updated_at=now() WHERE id=$1 AND owner_id=$2 RETURNING `+projectColumns, id, actor, archived))
	out.AccessRole = "owner"
	return out, err
}
func (s *Service) lock(ctx context.Context, actor, id string) (Project, error) {
	if !s.db.InTransaction(ctx) {
		return Project{}, fault.Conflict
	}
	p, err := s.access(ctx, actor, id, true)
	if err == nil && p.AccessRole == "viewer" {
		return Project{}, fault.Denied
	}
	return p, err
}
