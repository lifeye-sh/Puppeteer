package projectrelease

import (
	"strings"
	"time"

	"puppeteer/backend/internal/platform/artifactzip"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectenvironment"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectwindowsjob"
	"puppeteer/backend/internal/platform/projectwrapper"
)

// Deliberately OS-independent: the control plane usually runs on Linux. Exact
// spelling preserves ZIP path identity; never normalize away traversal or case.
func windowsPayloadPath(root, value string, directory bool) (string, error) {
	canonical := func(v string) bool {
		return len(v) > 3 && v[0] >= 'A' && v[0] <= 'Z' && v[1:3] == `:\` &&
			!strings.Contains(v, "/") && artifactzip.PortableName(strings.ReplaceAll(v[3:], `\`, "/"))
	}
	if !canonical(root) || !canonical(value) {
		return "", fault.Invalid
	}
	if value == root && directory {
		return ".", nil
	}
	if !strings.HasPrefix(value, root+`\`) {
		return "", fault.Invalid
	}
	path := strings.ReplaceAll(strings.TrimPrefix(value, root+`\`), `\`, "/")
	if !artifactzip.PortableName(path) {
		return "", fault.Invalid
	}
	return path, nil
}

func windowsWrapperProgram(c *RuntimeConfig) (projectwrapper.Program, error) {
	var out projectwrapper.Program
	if c == nil || c.Process == nil || c.Deployment == nil || c.Deployment.WindowsService == nil || c.Deployment.WindowsService.Hosting != "wrapper" {
		return out, fault.Invalid
	}
	p, d := c.Process, c.Deployment
	var err error
	if out.Executable, err = windowsPayloadPath(d.Directory, p.Executable, false); err != nil {
		return out, err
	}
	if out.WorkingDirectory, err = windowsPayloadPath(d.Directory, p.WorkingDirectory, true); err != nil {
		return out, err
	}
	out.Arguments = append([]string{}, p.Arguments...)
	out.Environment = []string{}
	out.MaxProcesses = d.WindowsService.MaxProcesses
	if out.Validate() != nil {
		return projectwrapper.Program{}, fault.Invalid
	}
	return out, nil
}

func windowsServiceProgram(c *RuntimeConfig) (projectwrapper.Program, error) {
	if c == nil || c.Process == nil || c.Deployment == nil || c.Deployment.WindowsService == nil {
		return projectwrapper.Program{}, fault.Invalid
	}
	if c.Deployment.WindowsService.Hosting == "wrapper" {
		return windowsWrapperProgram(c)
	}
	entry, e := windowsPayloadPath(c.Deployment.Directory, c.Process.Executable, false)
	if e != nil {
		return projectwrapper.Program{}, e
	}
	p := projectwrapper.Program{Executable: entry, WorkingDirectory: ".", Arguments: append([]string{}, c.Process.Arguments...), Environment: []string{}, MaxProcesses: 1}
	return p, p.Validate()
}

type WindowsPlanTarget struct {
	RetentionSupported bool
	RunnerID           string
	Platform           projectrunner.Platform
	Scope              projectwindowsjob.Scope
	ExecutionAllowed   bool
}

type WindowsPlanCheck struct {
	Code    string `json:"code"`
	Passed  bool   `json:"passed"`
	Message string `json:"message"`
}

// This is a configuration/advertised-capability check, not host preflight or a
// dispatch permit. It never contains payload paths, arguments, SIDs or secrets.
type WindowsPlanCompatibility struct {
	Scope          string             `json:"scope"`
	SnapshotSHA256 string             `json:"snapshotSha256"`
	Compatible     bool               `json:"compatible"`
	CanDeploy      bool               `json:"canDeploy"`
	CheckedAt      time.Time          `json:"checkedAt"`
	Checks         []WindowsPlanCheck `json:"checks"`
}

func CheckWindowsPlan(plan ReleasePlanDetail, assetID string, target *WindowsPlanTarget) WindowsPlanCompatibility {
	r := WindowsPlanCompatibility{Scope: "windows-plan-compatibility-v1", SnapshotSHA256: plan.SnapshotSHA256, Compatible: true, Checks: []WindowsPlanCheck{}}
	add := func(code string, passed bool, message string) {
		r.Checks = append(r.Checks, WindowsPlanCheck{code, passed, message})
		r.Compatible = r.Compatible && passed
	}
	s := plan.Snapshot
	_, snapshotHash, snapshotErr := snapshotDigest(s)
	add("fixed_plan", !plan.ConfigurationChanged && s.Version == 1 && ValidID(plan.ID) && ValidID(s.ProjectID) && ValidID(plan.UnitID) && plan.UnitID == s.Unit.ID && snapshotErr == nil && snapshotHash == plan.SnapshotSHA256, "计划摘要必须有效且与当前配置一致；配置变化后请重新生成计划。")
	mode := s.Unit.Mode == "windows-service" && s.Unit.TargetOS == "windows"
	add("windows_service", mode, "此检查只适用于 Windows 服务部署单元。")
	add("artifact_platform", s.Artifact.TargetOS == s.Unit.TargetOS && s.Artifact.TargetArch == s.Unit.TargetArch && artifactHash.MatchString(s.Artifact.SHA256), "固定制品的平台声明必须与部署单元一致；实际文件及运行时仍需在执行前检查。")
	c := s.Runtime
	valid := mode && c != nil && c.Deployment != nil && c.Deployment.WindowsService != nil && ValidateRuntime(s.Unit, c) == nil
	add("runtime", valid, "运行配置必须完整有效；包装器入口和工作目录必须位于声明的发布根目录内。")
	wrapped := valid && c.Deployment.WindowsService.Hosting == "wrapper"
	native := valid && !wrapped
	preparing := valid && c.Deployment.WindowsService.RuntimeConsumerUnit != ""
	hostMatches := target != nil && ((wrapped && target.Scope.NativeExecutable == "") || (native && target.Scope.NativeExecutable != ""))
	add("service_hosting", hostMatches, "原生 SCM 与包装器托管必须分别匹配目标 Agent 的单元配置。")
	policy := false
	if valid {
		w := c.Deployment.WindowsService
		policy = w.StartMode == "manual" && w.DisplayName == "Next Terminal "+w.Name && c.Process.StartTimeoutSeconds == 30 && c.Process.StopTimeoutSeconds == 10
	}
	add("service_policy", policy, "当前托管策略采用手动启动、Next Terminal 服务名称显示、30 秒启动和 10 秒停止超时。")
	program, programErr := windowsServiceProgram(c)
	add("payload_program", programErr == nil, "服务入口必须是制品内的 .exe；包装器使用的解释器须随制品提供。")
	healthOK := false
	if valid {
		healthOK = windowsPlanHealth(c.Health).Validate() == nil
		if preparing {
			healthOK = c.Health == (HealthConfig{Kind: "none"})
		}
	}
	add("health", healthOK, "服务发布需要 TCP 或 HTTP 健康检查。环境包准备只核对包和可执行入口。")
	add("variables", len(s.Variables) == 0 || wrapped && ValidateVariables(VariablesInput{Version: 1, Items: s.Variables}) == nil, "包装器可注入固定值和指定版本的项目密钥；原生 SCM 服务使用系统服务环境。")
	bound := false
	for _, t := range s.Targets {
		if t.AssetID == assetID && ValidID(assetID) {
			bound = true
		}
	}
	add("plan_target", bound, "目标必须属于该固定计划。")
	available := target != nil && target.Scope.Validate() == nil && target.Platform.Known() && target.Platform.OS == "windows"
	add("agent_preparation", available, "目标 Agent 必须在线并公告该单元的 Windows 准备能力。")
	matched := false
	if available && valid {
		v, w := target.Scope, c.Deployment.WindowsService
		matched = v.Owner.ProjectID == s.ProjectID && v.Owner.UnitID == plan.UnitID && v.Owner.TargetID == assetID && v.Owner.RunnerID == target.RunnerID && v.Name == w.Name && v.Account == w.Account && v.PublicationRoot == c.Deployment.Directory && target.Platform == (projectrunner.Platform{OS: s.Unit.TargetOS, Architecture: s.Unit.TargetArch})
		if native {
			matched = matched && v.NativeExecutable == program.Executable && (preparing || strings.EqualFold(v.NativeWorkingDirectory, c.Process.WorkingDirectory))
		}
		matched = matched && v.EnvironmentOnly() == preparing
		if preparing {
			matched = matched && c.ReviewedTemplate != nil && w.RuntimeConsumerUnit == v.RuntimeConsumerUnit && w.RuntimeConsumerName == v.RuntimeConsumerName && len(c.Process.Arguments) == 0
		}
	}
	add("target_binding", matched, "Agent 的项目、单元、资产、架构、发布根目录、服务名和账号必须与计划严格匹配。")
	add("version_retention", available && (preparing || target.RetentionSupported), "目标 Agent 必须支持所需的版本保留策略。环境包保留原有路径。")
	add("execution_opt_in", available && (preparing && !target.ExecutionAllowed || !preparing && target.ExecutionAllowed), "服务发布需开启执行权限。专用准备单元必须关闭服务执行。")
	return r
}

// Callers must create a durable attempt, current approval and exclusive asset
// reservation before dispatch. This compiler only binds immutable input; it does
// not allocate request IDs, revisions, leases or make a deployment ready.
func CompileWindowsPreparation(plan ReleasePlanDetail, assetID string, target WindowsPlanTarget, files projectrunner.FileRequest) (projectwindowsjob.PrepareRequest, error) {
	return compileWindowsPreparation(plan, assetID, target, files, nil)
}

func compileWindowsPreparation(plan ReleasePlanDetail, assetID string, target WindowsPlanTarget, files projectrunner.FileRequest, variables []projectenvironment.Variable) (projectwindowsjob.PrepareRequest, error) {
	var out projectwindowsjob.PrepareRequest
	if !CheckWindowsPlan(plan, assetID, &target).Compatible {
		return out, fault.Conflict
	}
	s, b := plan.Snapshot, files.Binding
	if b.ProjectID != s.ProjectID || b.PlanID != plan.ID || b.PlanSHA256 != plan.SnapshotSHA256 || b.TargetID != assetID || b.RunnerID != target.RunnerID || files.UnitID != plan.UnitID || files.Platform != target.Platform || files.ArtifactSHA256 != s.Artifact.SHA256 || s.Artifact.TargetOS != files.Platform.OS || s.Artifact.TargetArch != files.Platform.Architecture {
		return out, fault.Conflict
	}
	program, err := windowsServiceProgram(s.Runtime)
	if err != nil {
		return out, err
	}
	if len(variables) != len(s.Variables) {
		return out, fault.Conflict
	}
	for i, v := range variables {
		declared := s.Variables[i]
		if v.Name != declared.Name || declared.Value != nil && *declared.Value != v.Value {
			return out, fault.Conflict
		}
		program.Environment = append(program.Environment, v.Name+"="+v.Value)
	}
	out = projectwindowsjob.PrepareRequest{RetainVersions: s.Runtime.Deployment.RetainVersions, Files: files, Program: program, Health: windowsPlanHealth(s.Runtime.Health)}
	if target.Scope.EnvironmentOnly() {
		out.RetainVersions = 0
	}
	if err = out.Validate(target.Scope); err != nil {
		return projectwindowsjob.PrepareRequest{}, err
	}
	return out, nil
}

func windowsPlanHealth(h HealthConfig) projectprocess.Health {
	return projectprocess.Health{Kind: h.Kind, Port: h.Port, Path: h.Path, TLS: h.TLS, ExpectedStatus: h.ExpectedStatus, Timeout: time.Duration(h.TimeoutSeconds) * time.Second, Interval: time.Duration(h.IntervalSeconds) * time.Second, Attempts: h.Attempts}
}
