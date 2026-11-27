package projectrelease

import (
	"context"
	"fmt"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectenvironment"
	"puppeteer/backend/internal/platform/secretbox"
	"strings"
)

// Caller holds the plan/project authorization transaction. Only the fixed
// secret versions from that immutable plan are opened. The result goes directly
// to the authenticated runner; requests, database rows and audits store no value.
func (s *Service) deploymentEnvironment(ctx context.Context, plan PlanSnapshot, key []byte) ([]byte, error) {
	variables, e := s.resolveDeploymentVariables(ctx, plan, key)
	if e != nil {
		return nil, e
	}
	raw, e := projectenvironment.Encode(variables)
	if e != nil {
		return nil, fault.Invalid
	}
	return raw, nil
}

func (s *Service) resolveDeploymentVariables(ctx context.Context, plan PlanSnapshot, key []byte) ([]projectenvironment.Variable, error) {
	if !s.db.InTransaction(ctx) {
		return nil, fault.Conflict
	}
	variables := make([]projectenvironment.Variable, 0, len(plan.Variables))
	for _, v := range plan.Variables {
		if plan.Runtime != nil && plan.Runtime.Deployment != nil && plan.Runtime.Deployment.Systemd != nil && plan.Runtime.Deployment.Systemd.PersistentData && v.Name == "STATE_DIRECTORY" {
			return nil, fault.Invalid
		}
		value := ""
		if v.Value != nil {
			value = *v.Value
		} else {
			if len(key) == 0 || !ValidID(v.SecretID) || v.SecretVersion < 1 {
				return nil, fault.Denied
			}
			var sealed []byte
			if e := s.db.Row(ctx, `SELECT sealed FROM release_project_secret_versions WHERE project_id=$1 AND secret_id=$2 AND version=$3`, plan.ProjectID, v.SecretID, v.SecretVersion).Scan(&sealed); e != nil {
				return nil, e
			}
			raw, e := secretbox.Open(key, sealed, fmt.Sprintf("project-secret:%s:%s:%d", strings.ToLower(plan.ProjectID), v.SecretID, v.SecretVersion))
			if e != nil {
				return nil, fault.Conflict
			}
			value = string(raw)
			clear(raw)
		}
		variables = append(variables, projectenvironment.Variable{Name: v.Name, Value: value})
	}
	return variables, nil
}
