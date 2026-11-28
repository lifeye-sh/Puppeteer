package projectrelease

import (
	"context"
	"encoding/json"
	"net/url"
	"puppeteer/backend/internal/platform/fault"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type ProcessConfig struct {
	Executable          string   `json:"executable"`
	Arguments           []string `json:"arguments"`
	WorkingDirectory    string   `json:"workingDirectory"`
	StartTimeoutSeconds int      `json:"startTimeoutSeconds"`
	StopTimeoutSeconds  int      `json:"stopTimeoutSeconds"`
	RunTimeoutSeconds   int      `json:"runTimeoutSeconds"`
}
type HealthConfig struct {
	Kind            string `json:"kind"`
	Port            int    `json:"port"`
	Path            string `json:"path"`
	TLS             bool   `json:"tls"`
	ExpectedStatus  int    `json:"expectedStatus"`
	TimeoutSeconds  int    `json:"timeoutSeconds"`
	IntervalSeconds int    `json:"intervalSeconds"`
	Attempts        int    `json:"attempts"`
}
type RuntimeConfig struct {
	ReviewedTemplate *TemplateVersionRef `json:"reviewedTemplate,omitempty"`
	Process          *ProcessConfig      `json:"process"`
	Health           HealthConfig        `json:"health"`
	// Omitted for legacy configurations to preserve existing plan digests.
	Deployment   *DeploymentConfig   `json:"deployment,omitempty"`
	TaskResult   *TaskResultContract `json:"taskResult,omitempty"`
	TaskSchedule *TaskScheduleConfig `json:"taskSchedule,omitempty"`
}
type RuntimeInput struct {
	Version           int64          `json:"version"`
	Config            *RuntimeConfig `json:"config"`
	ClearTaskResult   bool           `json:"clearTaskResult,omitempty"`
	ClearTaskSchedule bool           `json:"clearTaskSchedule,omitempty"`
}
type UnitRuntime struct {
	Unit             Unit           `json:"unit"`
	Config           *RuntimeConfig `json:"config"`
	CanEdit          bool           `json:"canEdit"`
	ProcessAllowed   bool           `json:"processAllowed"`
	HealthAllowed    bool           `json:"healthAllowed"`
	TaskScheduleNext []time.Time    `json:"taskScheduleNext,omitempty"`
}

func runtimeModes(mode string) (bool, bool) {
	return contains([]string{"systemd", "windows-service", "task", "desktop"}, mode),
		contains([]string{"systemd", "windows-service", "iis-static", "iis-aspnet", "iis-proxy", "docker-compose"}, mode)
}

var drivePath = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
var deviceName = regexp.MustCompile(`^(CON|PRN|AUX|NUL|COM[1-9¹²³]|LPT[1-9¹²³])$`)

// Interpret paths for the target OS, never with the control-plane host's filepath rules.
func validTargetPath(value, os string) bool {
	if len(value) == 0 || len(value) > 2048 || !utf8.ValidString(value) || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return false
	}
	path := value
	switch os {
	case "linux":
		if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
			return false
		}
	case "windows":
		if !drivePath.MatchString(path) {
			return false
		}
		path = strings.ReplaceAll(path[3:], `\`, "/")
		if strings.ContainsAny(path, `:*?"<>|`) {
			return false
		}
	default:
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == "." || part == ".." {
			return false
		}
		if os == "windows" && part != "" {
			if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
				return false
			}
			if deviceName.MatchString(strings.ToUpper(strings.SplitN(part, ".", 2)[0])) {
				return false
			}
		}
	}
	return true
}
func legacyProxyProcess(mode string, config *RuntimeConfig) bool {
	return mode == "iis-proxy" && config != nil && config.Deployment == nil && config.Process != nil
}

func ValidateRuntime(unit Unit, config *RuntimeConfig) error {
	if config == nil || unit.Mode == "kubernetes" || unit.Mode == "windows-container" {
		return fault.Invalid
	}
	if config.Deployment != nil {
		if err := ValidateDeployment(unit, config.Deployment); err != nil {
			return err
		}
	}
	if config.TaskResult != nil {
		if unit.Mode != "task" || !config.TaskResult.Valid(unit.TargetOS) {
			return fault.Invalid
		}
	}
	if config.TaskSchedule != nil {
		if unit.Mode != "task" {
			return fault.Invalid
		}
		if _, err := config.TaskSchedule.Preview(time.Now()); err != nil {
			return err
		}
	}
	process, health := runtimeModes(unit.Mode)
	// Earlier releases allowed process-only drafts for proxy units. A
	// deployable proxy delegates process ownership to the backend service.
	if legacyProxyProcess(unit.Mode, config) {
		process = true
	}
	if process != (config.Process != nil) {
		return fault.Invalid
	}
	if p := config.Process; p != nil {
		if !validTargetPath(p.Executable, unit.TargetOS) || !validTargetPath(p.WorkingDirectory, unit.TargetOS) || strings.HasSuffix(p.Executable, "/") || unit.TargetOS == "windows" && strings.HasSuffix(p.Executable, `\`) {
			return fault.Invalid
		}
		if p.Arguments == nil || len(p.Arguments) > 64 || p.StartTimeoutSeconds < 1 || p.StartTimeoutSeconds > 3600 || p.StopTimeoutSeconds < 1 || p.StopTimeoutSeconds > 600 {
			return fault.Invalid
		}
		total := 0
		for _, arg := range p.Arguments {
			total += len(arg)
			if len(arg) > 2048 || !utf8.ValidString(arg) || strings.ContainsRune(arg, 0) {
				return fault.Invalid
			}
		}
		if total > 65536 {
			return fault.Invalid
		}
		if unit.Mode == "task" {
			if p.RunTimeoutSeconds < 1 || p.RunTimeoutSeconds > 86400 {
				return fault.Invalid
			}
		} else if p.RunTimeoutSeconds != 0 {
			return fault.Invalid
		}
	}
	if config.Deployment != nil && config.Deployment.WindowsService != nil && config.Deployment.WindowsService.Hosting == "wrapper" {
		if _, err := windowsWrapperProgram(config); err != nil {
			return err
		}
	}
	h := config.Health
	if h.Kind == "none" {
		if h != (HealthConfig{Kind: "none"}) {
			return fault.Invalid
		}
		return nil
	}
	if !health || !contains([]string{"tcp", "http"}, h.Kind) || h.Port < 1 || h.Port > 65535 || h.TimeoutSeconds < 1 || h.TimeoutSeconds > 60 || h.IntervalSeconds < h.TimeoutSeconds || h.IntervalSeconds > 300 || h.Attempts < 1 || h.Attempts > 60 {
		return fault.Invalid
	}
	if h.Kind == "tcp" {
		if h.Path != "" || h.TLS || h.ExpectedStatus != 0 {
			return fault.Invalid
		}
		return nil
	}
	// Origin-form path only. No URL authority, userinfo, query, fragment, or control characters.
	u, err := url.ParseRequestURI(h.Path)
	if err != nil || len(h.Path) > 2048 || !strings.HasPrefix(h.Path, "/") || strings.HasPrefix(h.Path, "//") || strings.ContainsAny(h.Path, `\?#`) || strings.IndexFunc(h.Path, unicode.IsSpace) >= 0 || strings.IndexFunc(h.Path, unicode.IsControl) >= 0 || u.Host != "" || u.Scheme != "" || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 || h.ExpectedStatus < 200 || h.ExpectedStatus > 399 {
		return fault.Invalid
	}
	return nil
}
func (s *Service) Runtime(ctx context.Context, actor, projectID, unitID string) (UnitRuntime, error) {
	var out UnitRuntime
	p, err := s.access(ctx, actor, projectID, false)
	if err != nil {
		return out, err
	}
	if !ValidID(unitID) {
		return out, fault.Invalid
	}
	out.Unit, err = scanUnit(s.db.Row(ctx, `SELECT `+unitColumns+` FROM release_units WHERE project_id=$1 AND id=$2`, projectID, unitID))
	if err != nil {
		return out, err
	}
	var raw []byte
	if err = s.db.Row(ctx, `SELECT runtime_config FROM release_units WHERE project_id=$1 AND id=$2`, projectID, unitID).Scan(&raw); err != nil {
		return out, err
	}
	if raw != nil {
		if err = json.Unmarshal(raw, &out.Config); err != nil {
			return out, err
		}
	}
	env, err := s.environment(ctx, projectID, out.Unit.EnvironmentID)
	if err != nil {
		return out, err
	}
	out.CanEdit = environmentAllowed(p, env, actor, "configure")
	out.ProcessAllowed, out.HealthAllowed = runtimeModes(out.Unit.Mode)
	out.ProcessAllowed = out.ProcessAllowed || legacyProxyProcess(out.Unit.Mode, out.Config)
	return out, nil
}
func (s *Service) SaveRuntime(ctx context.Context, actor, projectID, unitID string, in RuntimeInput, clear bool) error {
	if err := s.editUnitTargets(ctx, actor, projectID, unitID, in.Version); err != nil {
		return err
	}
	unit, err := scanUnit(s.db.Row(ctx, `SELECT `+unitColumns+` FROM release_units WHERE project_id=$1 AND id=$2`, projectID, unitID))
	if err != nil {
		return err
	}
	var raw []byte
	if !clear {
		if in.Config == nil || (in.ClearTaskResult && (unit.Mode != "task" || in.Config.TaskResult != nil)) ||
			(in.ClearTaskSchedule && (unit.Mode != "task" || in.Config.TaskSchedule != nil)) {
			return fault.Invalid
		}
		// A legacy client can replace its known fields without erasing newer task settings.
		keepResult := !in.ClearTaskResult && in.Config.TaskResult == nil
		keepSchedule := !in.ClearTaskSchedule && in.Config.TaskSchedule == nil
		if unit.Mode == "task" && (keepResult || keepSchedule) {
			var previous []byte
			if err = s.db.Row(ctx, `SELECT runtime_config FROM release_units WHERE project_id=$1 AND id=$2`, projectID, unitID).Scan(&previous); err != nil {
				return err
			}
			if previous != nil {
				var saved RuntimeConfig
				if err = json.Unmarshal(previous, &saved); err != nil {
					return err
				}
				if keepResult {
					in.Config.TaskResult = saved.TaskResult
				}
				if keepSchedule {
					in.Config.TaskSchedule = saved.TaskSchedule
				}
			}
		}
		if err = ValidateRuntime(unit, in.Config); err != nil {
			return err
		}
		if d := in.Config.Deployment; d != nil && in.Config.ReviewedTemplate == nil && (d.Systemd != nil && d.Systemd.EnvironmentOnly || d.WindowsService != nil && d.WindowsService.RuntimeConsumerUnit != "") {
			return fault.Invalid
		}
		if in.Config.ReviewedTemplate != nil {
			if err = s.checkReviewedTemplate(ctx, projectID, unit, in.Config); err != nil {
				return err
			}
		}
		raw, err = json.Marshal(in.Config)
		if err != nil {
			return err
		}
	}
	if _, err = s.db.Exec(ctx, `UPDATE release_units SET runtime_config=$3,version=version+1,updated_at=now() WHERE project_id=$1 AND id=$2`, projectID, unitID, raw); err != nil {
		return err
	}
	return s.touchProject(ctx, projectID)
}
