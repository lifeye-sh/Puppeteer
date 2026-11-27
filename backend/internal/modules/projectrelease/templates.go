package projectrelease

import (
	"context"
	"path"
	"puppeteer/backend/internal/platform/fault"
	"strings"
)

const RuntimeTemplateRevision = 1

type RuntimeTemplate struct {
	Hosting             string   `json:"hosting,omitempty"`
	ID                  string   `json:"id"`
	Name                string   `json:"name"`
	Revision            int      `json:"revision"`
	Runtime             string   `json:"runtime"`
	TargetOS            string   `json:"targetOS"`
	Mode                string   `json:"mode"`
	RequiresInterpreter bool     `json:"requiresInterpreter"`
	RequiresEntry       bool     `json:"requiresEntry"`
	Requirements        []string `json:"requirements"`
}
type RuntimeTemplates struct {
	Items       []RuntimeTemplate `json:"items"`
	UnitVersion int64             `json:"unitVersion"`
	CanEdit     bool              `json:"canEdit"`
}
type RuntimeTemplateInput struct {
	UpstreamPort        int      `json:"upstreamPort,omitempty"`
	ServiceName         string   `json:"serviceName,omitempty"`
	Account             string   `json:"account,omitempty"`
	SCMWorkingDirectory string   `json:"scmWorkingDirectory,omitempty"`
	Arguments           []string `json:"arguments,omitempty"`
	RuntimeConsumerUnit string   `json:"runtimeConsumerUnit,omitempty"`
	RuntimeConsumerName string   `json:"runtimeConsumerName,omitempty"`
	ID                  string   `json:"id"`
	Revision            int      `json:"revision"`
	UnitVersion         int64    `json:"unitVersion"`
	Directory           string   `json:"directory"`
	Entry               string   `json:"entry"`
	Interpreter         string   `json:"interpreter"`
	User                string   `json:"user"`
	Group               string   `json:"group,omitempty"`
	Port                int      `json:"port"`
}
type RuntimeTemplatePreview struct {
	SHA256      string          `json:"sha256,omitempty"`
	Template    RuntimeTemplate `json:"template"`
	UnitVersion int64           `json:"unitVersion"`
	Config      *RuntimeConfig  `json:"config"`
}

// Templates describe reviewed configuration defaults, never host capabilities.
// Their requirements remain explicit until a remote preflight provides evidence.
func runtimeTemplates(u Unit, c Component) []RuntimeTemplate {
	out := []RuntimeTemplate{}
	if !contains([]string{"files", "systemd", "windows-service", "iis-static", "iis-aspnet", "iis-proxy"}, u.Mode) {
		return out
	}
	t := RuntimeTemplate{ID: u.TargetOS + "-" + u.Mode + "-" + c.Runtime, Name: u.TargetOS + " / " + u.Mode + " / " + c.Runtime, Revision: RuntimeTemplateRevision, Runtime: c.Runtime, TargetOS: u.TargetOS, Mode: u.Mode, Requirements: []string{"使用与目标操作系统和 CPU 架构相符的固定制品；发布根目录必须由 Agent 显式授权。"}}
	process := u.Mode == "systemd" || u.Mode == "windows-service"
	t.RequiresEntry = process
	t.RequiresInterpreter = process && contains([]string{"nodejs", "python", "java", "dotnet"}, c.Runtime)
	switch c.Runtime {
	case "nodejs":
		t.Requirements = append(t.Requirements, "核对 Node.js 版本与项目 engines；依赖在隔离构建环境按锁文件安装，原生扩展必须匹配目标平台。")
	case "python":
		t.Requirements = append(t.Requirements, "使用目标资产上的独立 Python 虚拟环境与固定依赖；不要直接搬运其他路径或系统生成的虚拟环境。")
	case "go":
		t.Requirements = append(t.Requirements, "发布编译后的程序；使用 CGO 时还需核对目标动态库和 ABI，部署资产不要求 Go 编译器。")
	case "java":
		t.Requirements = append(t.Requirements, "核对目标 JRE 版本与应用 class 版本，并确认内存参数符合资产限制。")
	case "dotnet":
		t.Requirements = append(t.Requirements, "核对框架依赖/自包含发布类型、RID 与 .NET 运行时；IIS ASP.NET Core 需匹配 Hosting Bundle。")
	case "static":
	case "custom":
		t.Requirements = append(t.Requirements, "核对程序入口、动态库、运行账号和应用自身的服务协议。")
	default:
		return out
	}
	if u.Mode == "systemd" {
		t.Requirements = append(t.Requirements, "预先准备独立非 root 账号及服务组可读的发布目录；应用写入使用独立数据目录。")
	}
	if u.Mode == "windows-service" {
		t.Requirements = append(t.Requirements, "原生服务入口必须实现 SCM 协议；Node.js、Python 和普通 Go/控制台程序需要经审核的服务包装器，不能直接注册解释器为服务。", "核对服务账号的目录 ACL、工作目录、停止超时及子进程清理。")
	}
	if strings.HasPrefix(u.Mode, "iis-") {
		t.Requirements = append(t.Requirements, "核对 IIS 角色/模块、应用池账号目录 ACL 与站点绑定冲突；HTTPS 需单独校验证书及绑定归属。")
	}
	if u.Mode == "iis-proxy" {
		t.Requirements = append(t.Requirements, "单独部署后端服务并启用本机 HTTP 监听。在 IIS 安装 URL Rewrite 和 ARR 并启用代理。使用固定上游端口生成站点配置制品。")
	}
	if u.Mode == "iis-aspnet" && c.Runtime == "dotnet" {
		t.Name = "IIS / ASP.NET Core"
		out = append(out, t)
		framework := t
		framework.ID += "-framework"
		framework.Name = "IIS / ASP.NET Framework 4.x"
		framework.Hosting = "aspnet-framework"
		framework.Requirements = []string{"确认目标 Windows Server 已启用应用所需的 ASP.NET 4.x 与 IIS 角色服务。", "核对应用所需 .NET Framework 版本、应用池身份和发布目录 ACL。", "确认站点绑定可用，HTTPS 绑定需要核对证书及归属。"}
		return append(out, framework)
	}
	if u.Mode != "windows-service" {
		out = append(out, t)
	}
	if u.Mode == "systemd" && t.RequiresInterpreter {
		bundle := t
		bundle.ID += "-environment"
		bundle.Name = "准备独立运行时包 / " + c.Runtime
		bundle.Hosting = "environment"
		bundle.RequiresInterpreter = false
		bundle.Requirements = []string{"使用含目标平台运行时及依赖的固定 ZIP。指定包内可执行入口，发布目录和同名运行账号、组必须匹配本地授权。", "该专用单元只预置包并复验文件，完成后可复制固定入口路径供应用使用。每个版本使用独立目录，保留既有引用。"}
		out = append(out, bundle)
	}
	if u.Mode == "windows-service" && c.Runtime != "static" {
		wrapper := t
		wrapper.ID += "-wrapper"
		wrapper.Hosting = "wrapper"
		wrapper.Name += " / 包装器托管"
		wrapper.Requirements = []string{"使用固定 Windows 制品，入口 .exe 和自包含解释器必须位于发布根目录内；参数中的应用入口使用相对路径。", "包装器使用低权限内置账号与独立服务 SID，限制进程树数量；当前固定手动启动及 30 秒启动、10 秒停止超时。", "配置预览不表示已具备部署条件；仍需 Agent 单元预置、固定计划检查与发布协调器。"}
		out = append(out, wrapper)
		native := t
		native.ID += "-native"
		native.Hosting = "native"
		native.Name = "原生 SCM 服务 / " + c.Runtime
		native.RequiresInterpreter = false
		native.Requirements = []string{"制品中的原生服务 .exe 必须实现 SCM 协议。请填写 Agent 登记的服务短名、低权限账户和 Windows 系统目录。"}
		out = append(out, native)
		if t.RequiresInterpreter {
			bundle := t
			bundle.ID += "-environment"
			bundle.Name = "准备 Windows 专用运行时包 / " + c.Runtime
			bundle.Hosting = "environment"
			bundle.RequiresInterpreter = false
			bundle.Requirements = []string{"选择与目标 Windows 架构一致的可重定位运行时 ZIP，指定包内解释器 .exe。", "填写同项目、环境和资产中的消费服务单元 ID 和其本地服务短名。准备程序核对消费服务 SID 和每个版本的只读 ACL。"}
			out = append(out, bundle)
		}
	}
	return out
}

func templatePreview(u Unit, c Component, in RuntimeTemplateInput) (RuntimeTemplatePreview, error) {
	var out RuntimeTemplatePreview
	var selected *RuntimeTemplate
	for _, t := range runtimeTemplates(u, c) {
		if t.ID == in.ID {
			v := t
			selected = &v
			break
		}
	}
	if selected == nil || in.Revision != selected.Revision || in.UnitVersion != u.Version {
		return out, fault.Conflict
	}
	if !validTargetPath(in.Directory, u.TargetOS) {
		return out, fault.Invalid
	}
	d := &DeploymentConfig{Directory: in.Directory, RetainVersions: 3}
	config := &RuntimeConfig{Health: HealthConfig{Kind: "none"}, Deployment: d}
	if selected.RequiresEntry {
		// Artifact entries are relative portable paths, even on a Windows target.
		if in.Entry == "" || in.Entry == "." || path.Clean(in.Entry) != in.Entry || strings.HasPrefix(in.Entry, "/") || strings.HasPrefix(in.Entry, "../") || in.Entry == ".." || strings.ContainsAny(in.Entry, "\\:\x00") {
			return out, fault.Invalid
		}
		base := strings.TrimRight(in.Directory, "\\/") + "/current"
		if u.TargetOS == "windows" && u.Mode == "windows-service" {
			base = in.Directory
		}
		if u.TargetOS == "windows" {
			base = strings.ReplaceAll(base, "/", "\\")
		}
		join := func(part string) string {
			if u.TargetOS == "windows" {
				return base + "\\" + strings.ReplaceAll(part, "/", "\\")
			}
			return base + "/" + part
		}
		if !validTargetPath(join(in.Entry), u.TargetOS) {
			return out, fault.Invalid
		}
		executable := join(in.Entry)
		args := []string{}
		if selected.RequiresInterpreter {
			if !validTargetPath(in.Interpreter, u.TargetOS) {
				return out, fault.Invalid
			}
			executable = in.Interpreter
			args = append(args, join(in.Entry))
			if selected.Hosting == "wrapper" {
				args = []string{strings.ReplaceAll(in.Entry, `\`, "/")}
			}
			if c.Runtime == "java" {
				args = append([]string{"-jar"}, args...)
			}
		} else if in.Interpreter != "" {
			return out, fault.Invalid
		}
		working := base
		if selected.Hosting == "native" {
			if !strings.HasSuffix(strings.ToLower(in.Entry), ".exe") || !validTargetPath(in.SCMWorkingDirectory, "windows") {
				return out, fault.Invalid
			}
			working = in.SCMWorkingDirectory
		}
		if len(in.Arguments) > 0 {
			args = append(args, in.Arguments...)
		}
		config.Process = &ProcessConfig{Executable: executable, Arguments: args, WorkingDirectory: working, StartTimeoutSeconds: 60, StopTimeoutSeconds: 30}
	} else if in.Entry != "" || in.Interpreter != "" {
		return out, fault.Invalid
	}
	if selected.Hosting != "native" && in.SCMWorkingDirectory != "" ||
		u.Mode != "windows-service" && (in.Account != "" || in.ServiceName != "") ||
		len(in.Arguments) > 0 && selected.Hosting != "native" && selected.Hosting != "wrapper" {
		return out, fault.Invalid
	}
	switch u.Mode {
	case "systemd":
		group := in.Group
		if group == "" {
			group = in.User
		}
		d.Systemd = &SystemdConfig{Name: u.Slug, User: in.User, Group: group, Restart: "on-failure", Enabled: true}
		if selected.Hosting == "environment" {
			if in.Port != 0 {
				return out, fault.Invalid
			}
			d.Systemd.EnvironmentOnly = true
			d.Systemd.Enabled = false
			d.Systemd.Restart = "no"
		}
	case "windows-service":
		name := in.ServiceName
		if name == "" {
			name = u.Slug
		}
		account := in.Account
		if account == "" {
			account = "LocalService"
		}
		if account != "LocalService" && account != "NetworkService" {
			return out, fault.Invalid
		}
		d.WindowsService = &WindowsServiceConfig{Name: name, DisplayName: "Next Terminal " + name, Hosting: "native", StartMode: "manual", Account: account}
		config.Process.StartTimeoutSeconds = 30
		config.Process.StopTimeoutSeconds = 10
		if selected.Hosting != "environment" && in.Port < 1 {
			return out, fault.Invalid
		}
		if selected.Hosting == "environment" {
			if in.Port != 0 || in.Group != "" || !strings.HasSuffix(strings.ToLower(in.Entry), ".exe") || in.RuntimeConsumerUnit == "" {
				return out, fault.Invalid
			}
			d.WindowsService.Hosting = "native"
			d.WindowsService.RuntimeConsumerUnit = strings.ToLower(in.RuntimeConsumerUnit)
			d.WindowsService.RuntimeConsumerName = in.RuntimeConsumerName
		}
		if selected.Hosting == "wrapper" {
			if in.Port < 1 {
				return out, fault.Invalid
			}
			d.WindowsService.Hosting = "wrapper"
			d.WindowsService.MaxProcesses = 16
		}
	case "iis-static", "iis-aspnet", "iis-proxy":
		d.IIS = &IISConfig{SiteName: u.Slug, ApplicationPool: u.Slug, ManagedRuntimeVersion: "none", PipelineMode: "Integrated", Bindings: []IISBinding{{Protocol: "http", IPAddress: "*", Port: in.Port}}}
		if selected.Hosting == "aspnet-framework" {
			d.IIS.ManagedRuntimeVersion = "v4.0"
		}
		d.IIS.UpstreamPort = in.UpstreamPort
	}
	if u.Mode != "iis-proxy" && in.UpstreamPort != 0 {
		return out, fault.Invalid
	}
	if u.Mode != "systemd" && (in.User != "" || in.Group != "") {
		return out, fault.Invalid
	}
	if (selected.Hosting != "environment" || u.TargetOS != "windows") && (in.RuntimeConsumerUnit != "" || in.RuntimeConsumerName != "") {
		return out, fault.Invalid
	}
	if u.Mode == "files" && in.Port != 0 {
		return out, fault.Invalid
	}
	if in.Port != 0 {
		if in.Port < 1 || in.Port > 65535 {
			return out, fault.Invalid
		}
		config.Health = HealthConfig{Kind: "http", Port: in.Port, Path: "/health", ExpectedStatus: 200, TimeoutSeconds: 5, IntervalSeconds: 10, Attempts: 6}
		if strings.HasPrefix(u.Mode, "iis-") {
			config.Health.Path = "/"
		}
	}
	if err := ValidateRuntime(u, config); err != nil {
		return out, err
	}
	return RuntimeTemplatePreview{Template: *selected, UnitVersion: u.Version, Config: config}, nil
}
func (s *Service) RuntimeTemplates(ctx context.Context, actor, projectID, unitID string) (RuntimeTemplates, error) {
	r, err := s.Runtime(ctx, actor, projectID, unitID)
	if err != nil {
		return RuntimeTemplates{}, err
	}
	c, err := s.component(ctx, projectID, r.Unit.ComponentID)
	if err != nil {
		return RuntimeTemplates{}, err
	}
	return RuntimeTemplates{Items: runtimeTemplates(r.Unit, c), UnitVersion: r.Unit.Version, CanEdit: r.CanEdit}, nil
}
func (s *Service) PreviewRuntimeTemplate(ctx context.Context, actor, projectID, unitID string, in RuntimeTemplateInput) (RuntimeTemplatePreview, error) {
	r, err := s.Runtime(ctx, actor, projectID, unitID)
	if err != nil {
		return RuntimeTemplatePreview{}, err
	}
	if !r.CanEdit {
		return RuntimeTemplatePreview{}, fault.Denied
	}
	c, err := s.component(ctx, projectID, r.Unit.ComponentID)
	if err != nil {
		return RuntimeTemplatePreview{}, err
	}
	preview, err := templatePreview(r.Unit, c, in)
	if err != nil {
		return preview, err
	}
	preview.SHA256, err = templateDigest(projectID, unitID, preview)
	return preview, err
}
