package projectiis

import (
	"context"
	_ "embed"
	"errors"
	"slices"
	"strings"
)

var ErrUnsupported = errors.New("native IIS manager unavailable")
var ErrDenied = errors.New("IIS deployment requires LocalSystem")
var ErrUncertain = errors.New("IIS mutation outcome requires inspection")

//go:embed manager.ps1
var managerScript string

// The embedded program contains no here-strings or continuation lines.
// Strip indentation and full-line comments before UTF-16 command-line encoding.
func fixedCommand() string {
	lines := strings.Split(managerScript, "\n")
	out := lines[:0]
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

type Result struct {
	AnonymousIdentity               string `json:"anonymousIdentity"`
	UsesVirtualDirectoryCredentials bool   `json:"usesVirtualDirectoryCredentials"`
	SHA256                          string `json:"sha256"`
	SiteState                       string `json:"siteState"`
	PoolState                       string `json:"poolState"`
	PhysicalPath                    string `json:"physicalPath"`
}

// PoolReadsAnonymousContent is only a compatibility observation for anonymous
// static content. It does not establish application health or authorize an
// authentication change; authenticated/impersonated application access requires
// its own preflight checks.
func (r Result) PoolReadsAnonymousContent() bool {
	return r.AnonymousIdentity == "application-pool" && !r.UsesVirtualDirectoryCredentials
}

type request struct {
	Action           string
	Desired          Definition
	Previous         *Definition
	PreserveBindings bool
	RequireProxy     bool
}

func prepare(action string, s Spec, old *Spec) (request, error) {
	d, err := Render(s)
	if err != nil {
		return request{}, err
	}
	q := request{Action: action, Desired: d}
	switch action {
	case "inspect-for-activation":
		q.Action = "inspect"
	case "stop-for-activation":
		q.Action = "stop"
	}
	q.RequireProxy = s.UpstreamPort != 0 && (action == "apply" || action == "start" || action != q.Action)
	if old != nil {
		previous, e := Render(*old)
		if e != nil || previous.Spec.Identity != s.Identity {
			return request{}, ErrInvalid
		}
		q.Previous = &previous
		// A stopped site can switch its content while keeping every existing
		// TLS registration intact. Clearing and re-adding a binding may change
		// HTTP.sys state shared with other applications.
		q.PreserveBindings = slices.Equal(d.Spec.Bindings, previous.Spec.Bindings)
	}
	switch q.Action {
	case "apply":
		if old != nil && !q.PreserveBindings {
			hasTLS := func(b Binding) bool { return b.Protocol == "https" }
			if slices.ContainsFunc(s.Bindings, hasTLS) || slices.ContainsFunc(old.Bindings, hasTLS) {
				return request{}, ErrUnsupported
			}
		}
	case "inspect", "start", "stop":
		if old != nil {
			return request{}, ErrInvalid
		}
	default:
		return request{}, ErrInvalid
	}
	return q, nil
}
func Install(ctx context.Context, s Spec) (Result, error) { return execute(ctx, "apply", s, nil) }
func Replace(ctx context.Context, old, next Spec) (Result, error) {
	return execute(ctx, "apply", next, &old)
}
func Inspect(ctx context.Context, s Spec) (Result, error) { return execute(ctx, "inspect", s, nil) }

// InspectForActivation checks the running site's replacement prerequisites
// before an execution reserves its journal or stages a candidate.
func InspectForActivation(ctx context.Context, s Spec) (Result, error) {
	return execute(ctx, "inspect-for-activation", s, nil)
}

// StopForActivation repeats the prerequisites under the manager lock before
// stopping a site that the operation intends to start again.
func StopForActivation(ctx context.Context, s Spec) (Result, error) {
	return execute(ctx, "stop-for-activation", s, nil)
}

func Start(ctx context.Context, s Spec) (Result, error) { return execute(ctx, "start", s, nil) }
func Stop(ctx context.Context, s Spec) (Result, error)  { return execute(ctx, "stop", s, nil) }
