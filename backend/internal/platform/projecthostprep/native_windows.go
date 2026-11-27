package projecthostprep

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	"puppeteer/backend/internal/platform/winprivate"
)

type windowsJournal struct{ tree *winprivate.MachineTree }

func InitDirectory(dir string) error { return (winprivate.MachineStore{}).CreateDirectory(dir) }

func openJournal(dir string) (journal, error) {
	if e := winprivate.RequireLocalSystem(); e != nil {
		return nil, e
	}
	r, e := os.OpenRoot(dir)
	if e != nil {
		return nil, e
	}
	defer r.Close()
	t, e := winprivate.OpenMachineTree(r)
	if e != nil {
		return nil, e
	}
	return windowsJournal{t}, nil
}
func (j windowsJournal) close() error                    { return j.tree.Close() }
func (j windowsJournal) create(n string, b []byte) error { return j.tree.CreateFile(n, b) }
func (j windowsJournal) read(n string) ([]byte, error)   { return j.tree.ReadFile(n, 4096) }

// Only these built-in PowerShell commands are run. Component names, product
// codes and local package paths are data, passed through environment variables.
func powershell(ctx context.Context, script string, vars ...string) (string, error) {
	sys, e := windows.GetSystemDirectory()
	if e != nil {
		return "", e
	}
	c := exec.CommandContext(ctx, filepath.Join(sys, "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", "$ErrorActionPreference='Stop';"+script)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	c.Env = []string{"SystemRoot=" + filepath.Dir(sys), "windir=" + filepath.Dir(sys), "PATH=" + sys,
		"PSModulePath=" + filepath.Join(sys, "WindowsPowerShell", "v1.0", "Modules")}
	for _, key := range []string{"TEMP", "TMP", "ProgramData", "ProgramFiles", "ProgramFiles(x86)", "CommonProgramFiles", "CommonProgramFiles(x86)"} {
		if val := os.Getenv(key); val != "" {
			c.Env = append(c.Env, key+"="+val)
		}
	}
	c.Env = append(c.Env, vars...)
	b, e := c.Output()
	if e != nil {
		return "", ErrSource
	}
	return strings.TrimSpace(string(b)), nil
}
func bootID(ctx context.Context) (string, error) {
	b, e := powershell(ctx, "(Get-CimInstance Win32_OperatingSystem).LastBootUpTime.ToUniversalTime().Ticks")
	if e != nil {
		return "", e
	}
	return nativeBoot(b)
}
func inspect(ctx context.Context, l Local) (string, error) {
	if l.Scope.Kind == "windows-feature" {
		out, e := powershell(ctx, "(Get-WindowsOptionalFeature -Online -FeatureName $env:NT_HOST_FEATURE).State.ToString()", "NT_HOST_FEATURE="+l.Scope.Package)
		if e != nil {
			return "", e
		}
		switch out {
		case "Enabled":
			return "ready", nil
		case "EnablePending", "DisablePending":
			return "waiting_restart", nil
		case "Disabled", "DisabledWithPayloadRemoved":
			return "missing", nil
		}
		return "", ErrSource
	}
	out, e := powershell(ctx, `$i=New-Object -ComObject WindowsInstaller.Installer;if($i.ProductState($env:NT_HOST_CODE) -eq 5){$i.ProductInfo($env:NT_HOST_CODE,'VersionString')}`, "NT_HOST_CODE="+l.Scope.ProductCode)
	if e != nil {
		return "", e
	}
	if out == l.Scope.Version {
		return "ready", nil
	}
	return "missing", nil
}

const verifyMSI = `$p=$env:NT_HOST_PACKAGE
if((Get-AuthenticodeSignature -LiteralPath $p).Status -ne 'Valid'){throw 'signature'}
$i=New-Object -ComObject WindowsInstaller.Installer
$db=$i.OpenDatabase($p,0)
function Prop([string]$name){$v=$db.OpenView("SELECT Value FROM Property WHERE Property='$name'");$v.Execute();$r=$v.Fetch();if($null -eq $r){throw 'metadata'};$r.StringData(1)}
if((Prop ProductCode) -cne $env:NT_HOST_CODE -or (Prop ProductVersion) -cne $env:NT_HOST_VERSION){throw 'identity'}
$v=$db.OpenView('SELECT Cabinet FROM Media');$v.Execute()
$found=$false;while($r=$v.Fetch()){$cab=$r.StringData(1);if(!$cab -or !$cab.StartsWith('#')){throw 'external cabinet'};$found=$true};if(!$found){throw 'missing media'}
`
const installMSI = `$p=$env:NT_HOST_PACKAGE
$exe=Join-Path ([Environment]::SystemDirectory) 'msiexec.exe'
$proc=Start-Process -FilePath $exe -ArgumentList @('/i', ('"'+$p+'"'), '/qn', '/norestart','REBOOT=ReallySuppress') -WindowStyle Hidden -Wait -PassThru
if($proc.ExitCode -eq 3010){'waiting_restart'}elseif($proc.ExitCode -eq 0){'installed'}else{throw 'install failed'}`

func verifyPackage(ctx context.Context, l Local, source string) error {
	_, e := powershell(ctx, verifyMSI, "NT_HOST_PACKAGE="+source, "NT_HOST_CODE="+l.Scope.ProductCode, "NT_HOST_VERSION="+l.Scope.Version)
	return e
}

func install(ctx context.Context, l Local, source string) (string, error) {
	if l.Scope.Kind == "windows-feature" {
		return powershell(ctx, `$r=Enable-WindowsOptionalFeature -Online -FeatureName $env:NT_HOST_FEATURE -All -NoRestart -LimitAccess;if($r.RestartNeeded){'waiting_restart'}else{'installed'}`, "NT_HOST_FEATURE="+l.Scope.Package)
	}
	// The source name is a digest in a LocalSystem-private directory. Pin the
	// file against replacement and writes through the complete installer call.
	path, e := windows.UTF16PtrFromString(source)
	if e != nil {
		return "", e
	}
	h, e := windows.CreateFile(path, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return "", e
	}
	defer windows.CloseHandle(h)
	if e = verifySource(ctx, source, l.Scope.SHA256); e != nil {
		return "", e
	}
	return powershell(ctx, installMSI, "NT_HOST_PACKAGE="+source, "NT_HOST_CODE="+l.Scope.ProductCode, "NT_HOST_VERSION="+l.Scope.Version)
}
