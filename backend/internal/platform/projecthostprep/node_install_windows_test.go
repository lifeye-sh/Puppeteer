package projecthostprep

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sys/windows"
	"puppeteer/backend/internal/platform/winprivate"
)

const nodeMSIDigest = "2c0cc97ec64c1e4111362e1e32e0547fd870e4d9c79ec844c117da583f21b386"
const nodeMSICode = "{EA4A8E4A-F5BF-454F-B107-666BE3F30608}"
const nodeMSIVersion = "22.14.0"

type pilotMSI struct {
	kind, version, code, family, digest, modeVariable string
}

var nodePilotMSI = pilotMSI{"nodejs", nodeMSIVersion, nodeMSICode, "{47C07A3A-42EF-4213-A85D-8F5A59077C28}", nodeMSIDigest, "NT_PDR_WINDOWS_FRESH_NODE_MSI"}
var goPilotMSI = pilotMSI{"go", "1.27.4", "{9FEBB373-7C3F-4693-A296-BEBB83EDF4A4}", "{22EA7650-4AC6-4001-BF29-F4B8775DB1C0}", "ae9e383a027ac83c227efd0be3173bf98bccfa5d966a206dff7998f4a3d8449c", "NT_PDR_WINDOWS_FRESH_GO_MSI"}

type runtimeHostSnapshot struct {
	ProductState     int
	Related          int
	Registered       int
	Directories      int
	PathMatches      int
	PendingReboot    bool
	PathSHA          string
	RegistrationsSHA string
}

// Query both registry views and MSI's upgrade family. Do not use Win32_Product,
// which can cause Windows Installer to repair products during enumeration.
const runtimeReadHost = `
$i=New-Object -ComObject WindowsInstaller.Installer
$code=$env:NT_PILOT_CODE
$family=$env:NT_PILOT_FAMILY
$go=$env:NT_PILOT_KIND -eq 'go'
if($go){
 $label='^(?:Go Programming Language|Golang)(?:\s|$)';$dir='Go';$binary='go.exe';$vendorKey='Software\GoProgrammingLanguage'
 $paths='(?i)(?:^|[\\/])(?:go|golang|go[0-9][^\\/]*|goenv|gvm)(?:[\\/]|$)'
 $variables=@('GOROOT','GOPATH','GOBIN','GOENV','GOTOOLCHAIN')
}else{
 $label='^Node\.js(?:\s|$)';$dir='nodejs';$binary='node.exe';$vendorKey='Software\Node.js'
 $paths='(?i)(?:^|[\\/])(?:nodejs|node\.js|nvm|fnm|volta|nodist)(?:[\\/]|$)'
 $variables=@('NVM_HOME','NVM_SYMLINK','NODE_PATH','NODE_HOME','VOLTA_HOME','FNM_DIR')
}
$sysEnv=Get-Item 'HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager\Environment'
$userEnv=Get-Item -LiteralPath 'HKCU:\Environment' -ErrorAction SilentlyContinue
$path=$sysEnv.GetValue('Path','',[Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
$userPath=''
if($null -ne $userEnv){$userPath=$userEnv.GetValue('Path','',[Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)}
function RawValue($key,[string]$name){
 if($null -eq $key -or $key.GetValueNames() -notcontains $name){return '<absent>'}
 return ([string]$key.GetValueKind($name))+'|'+([string]$key.GetValue($name,'',[Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames))
}
$envProof=@();foreach($k in @($sysEnv,$userEnv)){foreach($n in @('Path')+$variables){$envProof+=RawValue $k $n}}
$items=@()
$runtimeCount=0
foreach($view in @('Registry64','Registry32')){
 $reg=[Microsoft.Win32.RegistryKey]::OpenBaseKey([Microsoft.Win32.RegistryHive]::LocalMachine,[Microsoft.Win32.RegistryView]$view)
 $un=$reg.OpenSubKey('SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall')
 if($null -eq $un){throw 'uninstall view unavailable'}
 foreach($name in $un.GetSubKeyNames()){
  $key=$un.OpenSubKey($name)
  if($null -eq $key){throw 'registration changed during enumeration'}
  $display=[string]$key.GetValue('DisplayName','')
  $ver=[string]$key.GetValue('DisplayVersion','')
  $items+=($view+'|'+$name+'|'+$display+'|'+$ver)
  if($display -match $label -or $name -eq $code){$runtimeCount++}
  $key.Close()
 }
 foreach($n in @($vendorKey,('SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\'+$binary))){
  $k=$reg.OpenSubKey($n);if($null -ne $k){$runtimeCount++;$k.Close()}
 }
 $un.Close();$reg.Close()
 $userReg=[Microsoft.Win32.RegistryKey]::OpenBaseKey([Microsoft.Win32.RegistryHive]::CurrentUser,[Microsoft.Win32.RegistryView]$view)
 $key=$userReg.OpenSubKey($vendorKey);if($null -ne $key){$runtimeCount++;$key.Close()};$userReg.Close()
}
$dirs=0
foreach($d in @($env:ProgramFiles,${env:ProgramFiles(x86)})){
 if($d -and (Test-Path -LiteralPath (Join-Path $d $dir))){$dirs++}
}
if($go){
 foreach($extra in @((Join-Path ([IO.Path]::GetPathRoot($env:windir)) 'Go'),(Join-Path ([Environment]::GetFolderPath('UserProfile')) 'go'))){if(Test-Path -LiteralPath $extra){$dirs++}}
}
$pathCount=0
foreach($entry in (($path+';'+$userPath) -split ';')){
 $part=[Environment]::ExpandEnvironmentVariables($entry.Trim().Trim('"'))
 if(!$part){continue}
 if($part -match $paths -or
   (([IO.Path]::IsPathRooted($part)) -and (Test-Path -LiteralPath (Join-Path $part $binary)))){$pathCount++}
}
foreach($n in $variables){if($sysEnv.GetValue($n) -or ($null -ne $userEnv -and $userEnv.GetValue($n))){$pathCount++}}
function Hash([string]$s){$h=[Security.Cryptography.SHA256]::Create();try{([BitConverter]::ToString($h.ComputeHash([Text.Encoding]::UTF8.GetBytes($s)))).Replace('-','').ToLowerInvariant()}finally{$h.Dispose()}}
$pending=(Test-Path 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Component Based Servicing\RebootPending') -or (Test-Path 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\WindowsUpdate\Auto Update\RebootRequired')
$mgr=Get-Item 'HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager'
if($mgr.GetValue('PendingFileRenameOperations')){$pending=$true}
$related=0;foreach($product in $i.RelatedProducts($family)){if($product){$related++}}
[pscustomobject]@{ProductState=$i.ProductState($code);Related=$related;Registered=$runtimeCount;Directories=$dirs;PathMatches=$pathCount;PendingReboot=$pending;PathSHA=(Hash ($envProof -join [char]10));RegistrationsSHA=(Hash (($items|Sort-Object) -join [char]10))}|ConvertTo-Json -Compress
`

func (p pilotMSI) snapshot(ctx context.Context) (runtimeHostSnapshot, error) {
	var s runtimeHostSnapshot
	out, err := powershell(ctx, runtimeReadHost, "NT_PILOT_KIND="+p.kind, "NT_PILOT_CODE="+p.code, "NT_PILOT_FAMILY="+p.family)
	if err != nil {
		return s, err
	}
	err = json.Unmarshal([]byte(out), &s)
	return s, err
}

func (s runtimeHostSnapshot) empty() bool {
	return s.ProductState == -1 && s.Related == 0 && s.Registered == 0 && s.Directories == 0 && s.PathMatches == 0 && !s.PendingReboot && len(s.PathSHA) == 64 && len(s.RegistrationsSHA) == 64
}

// Opt in only on the named Windows pilot. Capture the host baseline twice before
// installing. Cleanup uses only Windows Installer's standard uninstall command
// for the absent-at-baseline product; never rewrite PATH or delete system files.
func TestWindowsFirstNodeMSIHostPreparation(t *testing.T) { runFirstMSIPilot(t, nodePilotMSI) }
func TestWindowsFirstGoMSIHostPreparation(t *testing.T)   { runFirstMSIPilot(t, goPilotMSI) }
func runFirstMSIPilot(t *testing.T, p pilotMSI) {
	t.Helper()
	mode := os.Getenv(p.modeVariable)
	if mode != "install" && mode != "inspect" {
		t.Skip("named LocalSystem pilot opt-in required")
	}
	host, _ := os.Hostname()
	if host == "" || !strings.EqualFold(host, os.Getenv("NT_PDR_EXPECT_COMPUTER")) {
		t.Fatal("target hostname mismatch")
	}
	if err := winprivate.RequireLocalSystem(); err != nil {
		t.Fatal(err)
	}
	name, _ := windows.UTF16PtrFromString("Global\\NextTerminal-PDR-MSI-Acceptance")
	lock, err := windows.CreateMutex(nil, true, name)
	if err != nil {
		if lock != 0 {
			windows.CloseHandle(lock)
		}
		t.Fatal("another acceptance process or unavailable acceptance mutex")
	}
	defer windows.CloseHandle(lock)
	baseline, err := p.snapshot(t.Context())
	if err != nil {
		t.Fatal("machine inventory unavailable", err)
	}
	t.Logf("productState=%d relatedProducts=%d runtimeRegistrations=%d existingDirectories=%d runtimePathMatches=%d pendingReboot=%t PATH_ENV_SHA256=%s", baseline.ProductState, baseline.Related, baseline.Registered, baseline.Directories, baseline.PathMatches, baseline.PendingReboot, baseline.PathSHA)
	if !baseline.empty() {
		t.Fatal("machine is not a clean first-install candidate")
	}
	if mode == "inspect" {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(filepath.Dir(exe), p.digest+".msi")
	scope := Scope{ProjectID: uuid.NewString(), UnitID: uuid.NewString(), Kind: "windows-runtime-msi", Package: p.kind, Version: p.version, ProductCode: p.code, SHA256: p.digest}
	local := Local{Scope: scope, Directory: filepath.Join(os.Getenv("ProgramData"), "nt-pdr-first-msi-"+uuid.NewString())}
	if err = verifySource(t.Context(), media, scope.SHA256); err != nil {
		t.Fatal("fixed digest", err)
	}
	if err = verifyPackage(t.Context(), local, media); err != nil {
		t.Fatal("fixed vendor media", err)
	}
	if err = InitDirectory(local.Directory); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	msg := Message{Type: Stream, Operation: "apply", Scope: scope, AgentID: uuid.NewString(), AssetID: uuid.NewString(), RequestID: uuid.NewString(), QueryID: uuid.NewString(), PlanSHA: strings.Repeat("c", 64), Epoch: 1, IssuedAt: now, Deadline: now.Add(7 * time.Minute)}
	staged := filepath.Join(local.Directory, scope.SHA256+".msi")
	t.Cleanup(func() {
		for _, item := range []string{staged, filepath.Join(local.Directory, msg.RequestID+".json"), filepath.Join(local.Directory, msg.RequestID+".restart"), local.Directory} {
			if e := os.Remove(item); e != nil && !os.IsNotExist(e) {
				t.Error("test resource cleanup", e)
			}
		}
	})
	raw, err := os.ReadFile(media)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(staged, raw, 0600); err != nil {
		t.Fatal(err)
	}
	raw = nil
	if again, e := p.snapshot(t.Context()); e != nil || again != baseline {
		t.Fatal("machine changed before apply")
	}
	t.Cleanup(func() {
		c, end := context.WithTimeout(context.Background(), 5*time.Minute)
		defer end()
		current, e := p.snapshot(c)
		if e != nil {
			t.Error("cannot verify product for cleanup", e)
			return
		}
		if current.ProductState == 5 {
			var claimed attempt
			record, e := os.ReadFile(filepath.Join(local.Directory, msg.RequestID+".json"))
			if e != nil || json.Unmarshal(record, &claimed) != nil || claimed.Plan != msg.PlanSHA || claimed.Scope != scope.Digest() || claimed.Rejected {
				t.Error("current product has no matching installation claim; retained for operator review")
				return
			}
			state, e := inspect(c, local)
			if e != nil || state != "ready" {
				t.Error("product identity mismatch before uninstall")
				return
			}
			out, e := powershell(c, `$exe=Join-Path ([Environment]::SystemDirectory) 'msiexec.exe'
$p=Start-Process -FilePath $exe -ArgumentList @('/x',$env:NT_PILOT_CODE,'/qn','/norestart','REBOOT=ReallySuppress') -WindowStyle Hidden -Wait -PassThru
$p.ExitCode`, "NT_PILOT_CODE="+p.code)
			if e != nil || out != "0" {
				t.Errorf("exact ProductCode uninstall status %q (%v)", out, e)
			}
		}
		after, e := p.snapshot(c)
		if e != nil || after != baseline {
			t.Error("host differs from baseline after uninstall; compare MSI registrations, default directories, raw machine PATH and pending reboot")
			return
		}
		t.Log("exact ProductCode absent; installed-products fingerprint, machine PATH, default directories and reboot status match baseline")
	})
	for _, op := range []string{"apply", "check"} {
		msg.Operation = op
		msg.QueryID = uuid.NewString()
		result, e := Execute(t.Context(), local, msg, "windows")
		if e != nil || result.State != "ready" || !result.Valid(msg) {
			t.Fatalf("%s: receipt state=%q error=%v", op, result.State, e)
		}
		t.Log(op, result.State)
	}
	after, e := p.snapshot(t.Context())
	if e != nil || after.ProductState != 5 || after.Related < 1 || after.Directories < 1 {
		t.Fatal("installed product is missing from machine inventory")
	}
}

func TestWindowsNodeMSIReadOnlySnapshot(t *testing.T) {
	if os.Getenv("NT_PDR_CHECK_NODE_INVENTORY") != "1" {
		t.Skip("read-only inventory opt-in required")
	}
	baseline, err := nodePilotMSI.snapshot(t.Context())
	if err != nil || len(baseline.PathSHA) != 64 || len(baseline.RegistrationsSHA) != 64 {
		t.Fatal("could not read machine inventory", err)
	}
	t.Logf("machine inventory readable; clean first-install candidate=%t", baseline.empty())
}

func TestNodeMSIFirstInstallRefusals(t *testing.T) {
	clean := runtimeHostSnapshot{ProductState: -1, PathSHA: strings.Repeat("a", 64), RegistrationsSHA: strings.Repeat("b", 64)}
	if !clean.empty() {
		t.Fatal("clean machine was refused")
	}
	cases := map[string]func(*runtimeHostSnapshot){
		"Node in machine PATH":              func(s *runtimeHostSnapshot) { s.PathMatches = 1 },
		"existing default Node directory":   func(s *runtimeHostSnapshot) { s.Directories = 1 },
		"another release of the MSI family": func(s *runtimeHostSnapshot) { s.Related = 1 },
		"existing fixed product":            func(s *runtimeHostSnapshot) { s.ProductState = 5 },
		"other Node registration":           func(s *runtimeHostSnapshot) { s.Registered = 1 },
		"reboot already pending":            func(s *runtimeHostSnapshot) { s.PendingReboot = true },
		"unavailable PATH inventory":        func(s *runtimeHostSnapshot) { s.PathSHA = "" },
		"unavailable MSI inventory":         func(s *runtimeHostSnapshot) { s.RegistrationsSHA = "" },
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			current := clean
			set(&current)
			if current.empty() {
				t.Fatal("unsafe candidate was accepted")
			}
		})
	}
}

func TestWindowsGoMSIReadOnlySnapshot(t *testing.T) {
	if os.Getenv("NT_PDR_CHECK_GO_INVENTORY") != "1" {
		t.Skip("read-only Go inventory opt-in required")
	}
	snapshot, err := goPilotMSI.snapshot(t.Context())
	if err != nil || len(snapshot.PathSHA) != 64 || len(snapshot.RegistrationsSHA) != 64 {
		t.Fatal("could not read Go inventory", err)
	}
	t.Logf("Go productState=%d related=%d registered=%d dirs=%d pathMatches=%d pendingReboot=%t", snapshot.ProductState, snapshot.Related, snapshot.Registered, snapshot.Directories, snapshot.PathMatches, snapshot.PendingReboot)
	media := os.Getenv("NT_PDR_READONLY_GO_MSI")
	if media != "" {
		local := Local{Scope: Scope{ProductCode: goPilotMSI.code, Version: goPilotMSI.version}}
		if err := verifySource(t.Context(), media, goPilotMSI.digest); err != nil {
			t.Fatal(err)
		}
		if err := verifyPackage(t.Context(), local, media); err != nil {
			t.Fatal(err)
		}
	}
}
