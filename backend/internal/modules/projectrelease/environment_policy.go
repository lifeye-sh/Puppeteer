package projectrelease

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/platform/fault"
	"slices"
	"sort"
	"strings"
)

// Nil policies preserve existing configuration access. New write operations
// (deploy, approve, operate) default to the owner until explicitly delegated.
type EnvironmentPolicy struct {
	Prepare         []string `json:"prepare,omitempty"`
	Configure       []string `json:"configure"`
	Deploy          []string `json:"deploy"`
	Approve         []string `json:"approve"`
	Operate         []string `json:"operate"`
	RequireApproval bool     `json:"requireApproval"`
}
type EnvironmentPolicyInput struct {
	Version int64              `json:"version"`
	Policy  *EnvironmentPolicy `json:"policy"`
}
type EnvironmentAccess struct {
	Prepare         bool               `json:"prepare"`
	Version         int64              `json:"version"`
	Policy          *EnvironmentPolicy `json:"policy"`
	CanEdit         bool               `json:"canEdit"`
	Configure       bool               `json:"configure"`
	Deploy          bool               `json:"deploy"`
	Approve         bool               `json:"approve"`
	Operate         bool               `json:"operate"`
	RequireApproval bool               `json:"requireApproval"`
}

func environmentAllowed(p Project, env Environment, actor, action string) bool {
	if p.Archived {
		return false
	}
	if action != "configure" && action != "deploy" && action != "approve" && action != "operate" && action != "prepare" {
		return false
	}
	if p.AccessRole == "owner" {
		return true
	}
	if action != "approve" && p.AccessRole != "maintainer" {
		return false
	}
	if env.Policy == nil {
		return action == "configure"
	}
	var ids []string
	switch action {
	case "prepare":
		ids = env.Policy.Prepare
	case "configure":
		ids = env.Policy.Configure
	case "deploy":
		ids = env.Policy.Deploy
	case "approve":
		ids = env.Policy.Approve
	case "operate":
		ids = env.Policy.Operate
	}
	return slices.Contains(ids, strings.ToLower(actor))
}
func approvalRequired(env Environment) bool {
	return env.Tier == "production" || env.Policy != nil && env.Policy.RequireApproval
}

// AuthorizeEnvironment holds a shared project lock through the transaction,
// preventing a concurrent policy or membership change. Writers that must
// serialize with one another take their exclusive project lock at entry.
func (s *Service) AuthorizeEnvironment(ctx context.Context, actor, projectID, environmentID, action string) error {
	if !ValidID(environmentID) {
		return fault.Invalid
	}
	p, err := s.access(ctx, actor, projectID, false)
	if err != nil {
		return err
	}
	return s.authorizeProjectEnvironment(ctx, actor, p, environmentID, action)
}

func (s *Service) authorizeProjectEnvironment(ctx context.Context, actor string, p Project, environmentID, action string) error {
	env, err := s.environment(ctx, p.ID, environmentID)
	if err != nil {
		return err
	}
	if !environmentAllowed(p, env, actor, action) {
		return fault.Denied
	}
	var enabled bool
	if err = s.db.Row(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND status='enabled' AND deleted_at IS NULL)`, actor).Scan(&enabled); err != nil {
		return err
	}
	if !enabled {
		return fault.Denied
	}
	return nil
}
func (s *Service) EnvironmentAccess(ctx context.Context, actor, projectID, environmentID string) (EnvironmentAccess, error) {
	var out EnvironmentAccess
	if !ValidID(environmentID) {
		return out, fault.Invalid
	}
	p, err := s.access(ctx, actor, projectID, false)
	if err != nil {
		return out, err
	}
	env, err := s.environment(ctx, projectID, environmentID)
	if err != nil {
		return out, err
	}
	out = EnvironmentAccess{Version: env.Version, Policy: env.Policy, CanEdit: p.AccessRole == "owner" && !p.Archived, Configure: environmentAllowed(p, env, actor, "configure"), Deploy: environmentAllowed(p, env, actor, "deploy"), Approve: environmentAllowed(p, env, actor, "approve"), Operate: environmentAllowed(p, env, actor, "operate"), RequireApproval: approvalRequired(env)}
	out.Prepare = environmentAllowed(p, env, actor, "prepare")
	return out, nil
}
func (s *Service) SaveEnvironmentPolicy(ctx context.Context, actor, projectID, environmentID string, in EnvironmentPolicyInput) error {
	if err := s.secretOwner(ctx, actor, projectID); err != nil {
		return err
	}
	if !ValidID(environmentID) || in.Version < 1 {
		return fault.Invalid
	}
	env, err := s.environment(ctx, projectID, environmentID)
	if err != nil {
		return err
	}
	if env.Version != in.Version {
		return fault.Conflict
	}
	var raw []byte
	if in.Policy != nil {
		// Copy caller-owned slices before normalization.
		policy := *in.Policy
		if policy.Prepare == nil {
			policy.Prepare = []string{}
			if env.Policy != nil {
				policy.Prepare = append(policy.Prepare, env.Policy.Prepare...)
			}
		}
		groups := []*[]string{&policy.Configure, &policy.Deploy, &policy.Approve, &policy.Operate, &policy.Prepare}
		for i, group := range groups {
			if *group == nil || len(*group) > 100 {
				return fault.Invalid
			}
			ids := append([]string{}, (*group)...)
			seen := map[string]bool{}
			for j, id := range ids {
				id = strings.ToLower(id)
				if !ValidID(id) || seen[id] {
					return fault.Invalid
				}
				seen[id] = true
				ids[j] = id
				var role string
				err = s.db.Row(ctx, `SELECT m.role FROM release_project_members m JOIN users u ON u.id=m.user_id WHERE m.project_id=$1 AND m.user_id=$2 AND u.status='enabled' AND u.deleted_at IS NULL`, projectID, id).Scan(&role)
				if err != nil {
					if errors.Is(err, pgx.ErrNoRows) {
						return fault.Invalid
					}
					return err
				}
				if i != 2 && role != "maintainer" {
					return fault.Invalid
				}
			}
			sort.Strings(ids)
			*group = ids
		}
		raw, err = json.Marshal(policy)
		if err != nil {
			return err
		}
	}
	if _, err = s.db.Exec(ctx, `UPDATE release_environments SET access_policy=$3,version=version+1,updated_at=now() WHERE project_id=$1 AND id=$2`, projectID, environmentID, raw); err != nil {
		return err
	}
	return s.touchProject(ctx, projectID)
}
