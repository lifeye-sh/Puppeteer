package projectrelease

import "puppeteer/backend/internal/platform/fault"

type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}
type Mode struct {
	Value    string   `json:"value"`
	Label    string   `json:"label"`
	Systems  []string `json:"systems"`
	Kinds    []string `json:"kinds"`
	Runtimes []string `json:"runtimes"`
}
type Catalog struct {
	Kinds              []Option `json:"kinds"`
	Runtimes           []Option `json:"runtimes"`
	Tiers              []Option `json:"tiers"`
	Systems            []Option `json:"systems"`
	Architectures      []Option `json:"architectures"`
	Modes              []Mode   `json:"modes"`
	ExecutionAvailable bool     `json:"executionAvailable"`
}

// This catalog describes configuration compatibility, not certified target capabilities.
func ConfigurationCatalog() Catalog {
	serverKinds := []string{"web", "service", "worker", "console"}
	serverRuntimes := []string{"nodejs", "python", "go", "dotnet", "java", "custom"}
	return Catalog{
		Kinds:         []Option{{"web", "Web 应用"}, {"service", "后台服务"}, {"worker", "后台 Worker"}, {"console", "控制台程序"}, {"desktop", "桌面程序"}, {"static", "静态资源"}},
		Runtimes:      []Option{{"nodejs", "Node.js"}, {"python", "Python"}, {"go", "Go"}, {"dotnet", ".NET"}, {"java", "Java"}, {"static", "静态资源"}, {"custom", "自定义程序"}},
		Tiers:         []Option{{"development", "开发"}, {"test", "测试"}, {"staging", "预发布"}, {"production", "生产"}},
		Systems:       []Option{{"linux", "Linux"}, {"windows", "Windows"}},
		Architectures: []Option{{"amd64", "x64 / amd64"}, {"arm64", "ARM64"}},
		Modes: []Mode{
			{"files", "文件分发", []string{"linux", "windows"}, []string{"web", "service", "worker", "console", "desktop", "static"}, []string{"nodejs", "python", "go", "dotnet", "java", "static", "custom"}},
			{"systemd", "systemd 服务", []string{"linux"}, serverKinds, serverRuntimes},
			{"windows-service", "Windows 服务", []string{"windows"}, serverKinds, serverRuntimes},
			{"iis-static", "IIS 静态站点", []string{"windows"}, []string{"static"}, []string{"static"}},
			{"iis-aspnet", "IIS ASP.NET 应用", []string{"windows"}, []string{"web"}, []string{"dotnet"}},
			{"iis-proxy", "IIS 反向代理", []string{"windows"}, []string{"web"}, serverRuntimes},
			{"task", "一次性或定时任务", []string{"linux", "windows"}, []string{"console", "worker"}, serverRuntimes},
			{"desktop", "Windows 桌面程序", []string{"windows"}, []string{"desktop"}, serverRuntimes},
			{"docker-compose", "Docker Compose", []string{"linux"}, []string{"web", "service", "worker", "console", "static"}, []string{"nodejs", "python", "go", "dotnet", "java", "static", "custom"}},
			{"windows-container", "Windows 容器", []string{"windows"}, []string{"web", "service", "worker", "console", "static"}, []string{"nodejs", "python", "go", "dotnet", "java", "custom", "static"}},
			{"kubernetes", "Kubernetes Deployment", []string{"linux", "windows"}, []string{"web", "service", "worker", "console", "static"}, []string{"nodejs", "python", "go", "dotnet", "java", "static", "custom"}},
		},
		ExecutionAvailable: false,
	}
}
func hasOption(options []Option, value string) bool {
	for _, option := range options {
		if option.Value == value {
			return true
		}
	}
	return false
}
func contains(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}
func ValidateComponent(in *ComponentInput) error {
	if err := ValidateProject(&in.ProjectInput); err != nil {
		return err
	}
	catalog := ConfigurationCatalog()
	if !hasOption(catalog.Kinds, in.Kind) || !hasOption(catalog.Runtimes, in.Runtime) || (in.Kind == "static") != (in.Runtime == "static") {
		return fault.Invalid
	}
	return nil
}
func ValidateEnvironment(in *EnvironmentInput) error {
	if err := ValidateProject(&in.ProjectInput); err != nil {
		return err
	}
	if !hasOption(ConfigurationCatalog().Tiers, in.Tier) {
		return fault.Invalid
	}
	return nil
}
func ValidateUnit(in *UnitInput, component Component) error {
	if err := ValidateProject(&in.ProjectInput); err != nil {
		return err
	}
	catalog := ConfigurationCatalog()
	if !ValidID(in.ComponentID) || !ValidID(in.EnvironmentID) || !hasOption(catalog.Systems, in.TargetOS) || !hasOption(catalog.Architectures, in.TargetArch) {
		return fault.Invalid
	}
	if in.Mode == "windows-container" && in.TargetArch != "amd64" {
		return fault.Invalid
	}
	for _, mode := range catalog.Modes {
		if mode.Value == in.Mode && contains(mode.Systems, in.TargetOS) && contains(mode.Kinds, component.Kind) && contains(mode.Runtimes, component.Runtime) {
			return nil
		}
	}
	return fault.Invalid
}
