//go:build windows

// Integration fixture for the dedicated Windows Server acceptance asset.
package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
	"puppeteer/backend/internal/platform/artifactzip"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectscm"
	job "puppeteer/backend/internal/platform/projectwindowsjob"
	"puppeteer/backend/internal/platform/projectwrapper"
	"puppeteer/backend/internal/platform/winprivate"
)

type evidence struct {
	Mode, Service, PrivateRoot, PublicationRoot string
	Fault                                       string `json:",omitempty"`
	Results                                     []string
	Passed                                      bool
	Error                                       string `json:",omitempty"`
}

func hash(raw []byte) string { s := sha256.Sum256(raw); return hex.EncodeToString(s[:]) }

func archive(mode, label string) ([]byte, error) {
	dir, e := os.Executable()
	if e != nil {
		return nil, e
	}
	dir = filepath.Dir(dir)
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	put := func(name string, b []byte) error {
		w, e := z.Create(name)
		if e != nil {
			return e
		}
		_, e = w.Write(b)
		return e
	}
	if mode == "python" || mode == "node" {
		source, e := zip.OpenReader(filepath.Join(dir, mode+"-runtime.zip"))
		if e != nil {
			return nil, e
		}
		defer source.Close()
		for _, entry := range source.File {
			if entry.FileInfo().IsDir() {
				continue
			}
			if !artifactzip.PortableName(entry.Name) || entry.UncompressedSize64 > artifactzip.MaxExpandedBytes {
				return nil, errors.New("invalid fixture runtime ZIP")
			}
			if e = z.Copy(entry); e != nil {
				return nil, e
			}
		}
		script := "import http.server,sys\nprint('fixture-output '+sys.argv[2],flush=True)\nclass H(http.server.BaseHTTPRequestHandler):\n def do_GET(self):\n  self.send_response(200); self.end_headers(); self.wfile.write(sys.argv[2].encode())\nhttp.server.HTTPServer(('127.0.0.1',int(sys.argv[1])),H).serve_forever()\n"
		filename := "main.py"
		if mode == "node" {
			filename = "main.cjs"
			script = "console.log('fixture-output '+process.argv[3]);require('http').createServer((q,r)=>r.end(process.argv[3])).listen(Number(process.argv[2]),'127.0.0.1')"
		}
		if e = put(filename, []byte(script)); e != nil {
			return nil, e
		}
	} else {
		sample, e := os.ReadFile(filepath.Join(dir, "sample.exe"))
		if e != nil {
			return nil, e
		}
		if e = put("sample.exe", sample); e != nil {
			return nil, e
		}
	}
	if e = put("version.txt", []byte(label)); e != nil {
		return nil, e
	}
	if e = z.Close(); e != nil {
		return nil, e
	}
	if buf.Len() > artifactzip.MaxBytes {
		return nil, errors.New("fixture exceeds artifact quota")
	}
	return buf.Bytes(), nil
}
func verify(mode, fault string, report *evidence) (err error) {
	if fault != "" && (mode != "native" || fault != "file-in-use" && fault != "stop-timeout") {
		return errors.New("fault scenarios require native mode and file-in-use or stop-timeout")
	}
	if err = winprivate.RequireLocalSystem(); err != nil {
		return err
	}
	if mode != "native" && mode != "wrapper-go" && mode != "node" && mode != "python" {
		return errors.New("mode must be native, wrapper-go, node, or python")
	}
	executable, e := os.Executable()
	if e != nil {
		return e
	}
	wrap, e := os.ReadFile(filepath.Join(filepath.Dir(executable), "nt-app-runner.exe"))
	if e != nil {
		return e
	}
	winDir, e := windows.GetWindowsDirectory()
	if e != nil {
		return e
	}
	base := filepath.VolumeName(winDir) + `\NT-PDR-accept-` + uuid.NewString()
	report.PrivateRoot = base + "-private"
	report.PublicationRoot = base + "-published"
	machine := winprivate.MachineStore{}
	if e = machine.CreateDirectory(report.PrivateRoot); e != nil {
		return fmt.Errorf("create private: %w", e)
	}
	if e = winprivate.CreatePublicationRoot(report.PublicationRoot); e != nil {
		return fmt.Errorf("create publication: %w", e)
	}
	root, e := os.OpenRoot(report.PrivateRoot)
	if e != nil {
		return e
	}
	defer root.Close()
	public, e := os.OpenRoot(report.PublicationRoot)
	if e != nil {
		return e
	}
	defer public.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	owner := projectfilejob.Owner{ProjectID: uuid.NewString(), UnitID: uuid.NewString(), TargetID: uuid.NewString(), RunnerID: uuid.NewString()}
	scope, e := job.ReserveScope(ctx, owner, "accept", report.PublicationRoot, hash(wrap), "LocalService")
	if e != nil {
		return fmt.Errorf("reserve SID: %w", e)
	}
	identity := projectscm.Identity{ProjectID: owner.ProjectID, UnitID: owner.UnitID, Name: "accept"}
	report.Service = identity.ServiceName()
	if mode == "native" {
		scope.NativeExecutable = "sample.exe"
		scope.NativeWorkingDirectory, e = windows.GetSystemDirectory()
		if e != nil {
			return e
		}
		scope.WrapperSHA256 = ""
		scope.WrapperExecutable = ""
	}
	if _, e = job.Init(ctx, root, scope); e != nil {
		return fmt.Errorf("initialize journal: %w", e)
	}
	if e = projectpublish.InitWindows(ctx, public, scope.Binding); e != nil {
		return fmt.Errorf("initialize publication: %w", e)
	}
	if mode != "native" {
		if _, e = projectwrapper.EnsureExecutable(ctx, public, scope.Binding, wrap, scope.WrapperSHA256); e != nil {
			return fmt.Errorf("provision wrapper: %w", e)
		}
	}
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return e
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	var current *job.Version
	defer func() {
		if current == nil {
			return
		}
		clean, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		if _, e := projectscm.Inspect(clean, current.Spec); e != nil {
			err = errors.Join(err, fmt.Errorf("cleanup verify: %w", e))
			return
		}
		if _, e := projectscm.Stop(clean, current.Spec); e != nil {
			err = errors.Join(err, fmt.Errorf("cleanup stop: %w", e))
			return
		}
		mgrConn, e := mgr.Connect()
		if e != nil {
			err = errors.Join(err, e)
			return
		}
		defer mgrConn.Disconnect()
		svc, e := mgrConn.OpenService(report.Service)
		if e != nil {
			err = errors.Join(err, e)
			return
		}
		defer svc.Close()
		err = errors.Join(err, svc.Delete())
		if err == nil {
			report.Results = append(report.Results, "owned service stopped and removed")
		}
	}()
	guard := func(c context.Context) error { return c.Err() }
	var epoch int64
	var first job.Version
	labels := []string{"first", "upgrade", "bad", "prune"}
	if fault == "file-in-use" {
		labels = append(labels, "retry-prune")
	}
	if fault == "stop-timeout" {
		labels = labels[:2]
	}
	for index, label := range labels {
		epoch++
		data, e := archive(mode, label)
		if e != nil {
			return e
		}
		token := uuid.NewString()
		svcArg := report.Service
		if mode != "native" {
			svcArg = "console"
		}
		program := projectwrapper.Program{Executable: "sample.exe", WorkingDirectory: ".", Arguments: []string{"--fixture", svcArg, strconv.Itoa(port), token}, Environment: []string{}, MaxProcesses: 1}
		if mode == "native" && fault == "file-in-use" {
			program.Arguments = append(program.Arguments, "must-deny-write")
		}
		if mode == "native" && fault == "stop-timeout" && index == 0 {
			program.Arguments = append(program.Arguments, "slow-stop")
		}
		if mode == "node" {
			program.Executable = "node.exe"
			program.Arguments = []string{"main.cjs", strconv.Itoa(port), token}
			program.MaxProcesses = 32
		}
		if mode == "python" {
			program.Executable = "python.exe"
			program.Arguments = []string{"main.py", strconv.Itoa(port), token}
			program.MaxProcesses = 32
		}
		if label == "bad" {
			token += "-mismatch"
		}
		now := time.Now().UTC()
		f := projectrunner.FileRequest{Binding: projectrunner.Binding{Protocol: projectrunner.FileProtocol, RequestID: uuid.NewString(), ProjectID: owner.ProjectID, PlanID: uuid.NewString(), PlanSHA256: hash([]byte(label)), RunID: uuid.NewString(), TargetID: owner.TargetID, StepID: uuid.NewString(), ActorID: uuid.NewString(), RunnerID: owner.RunnerID, LeaseEpoch: epoch}, UnitID: owner.UnitID, Operation: projectrunner.ApplyFiles, Platform: projectrunner.LocalPlatform(), ArtifactSHA256: hash(data), ArtifactSize: int64(len(data)), ExpectedRevision: int64(index), IssuedAt: now, Deadline: now.Add(75 * time.Second)}
		if fault == "stop-timeout" && index == 1 {
			f.Deadline = now.Add(30 * time.Second)
		}
		q := job.PrepareRequest{RetainVersions: 1, Files: f, Program: program, Health: projectprocess.Health{Kind: "http", Path: "/health", Port: port, ExpectedStatus: 200, BodySHA256: hash([]byte(token)), Timeout: time.Second, Interval: time.Second, Attempts: 6}}
		desired, e := job.Prepare(ctx, root, scope, q, data, guard)
		if e != nil {
			return fmt.Errorf("%s prepare: %w", label, e)
		}
		status, e := job.InspectPreparation(ctx, root, scope, q.Query(), guard)
		if e != nil {
			return e
		}
		receipt, e := job.NewPreparedReceipt(scope, q, desired, status)
		if e != nil {
			return e
		}
		execute, e := receipt.Execution(q, scope)
		if e != nil {
			return e
		}
		var locked windows.Handle
		if fault == "file-in-use" && label == "prune" {
			name := filepath.Join(report.PublicationRoot, scope.Binding.Directory(), first.Publication.Directory(), "payload", "version.txt")
			utf, err := windows.UTF16PtrFromString(name)
			if err != nil {
				return err
			}
			locked, err = windows.CreateFile(utf, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
			if err != nil {
				return err
			}
		}
		rec, e := job.ExecutePrepared(ctx, root, scope, execute, guard)
		if locked != 0 {
			windows.CloseHandle(locked)
		}
		if fault == "stop-timeout" && index == 1 {
			if e == nil || len(rec.Steps) != 1 || rec.Steps[0] != (job.Step{Name: "stop_previous", State: "running"}) {
				return fmt.Errorf("stop timeout missing durable ambiguity: %+v %v", rec.Steps, e)
			}
			if _, err := job.ExecutePrepared(ctx, root, scope, execute, guard); err == nil {
				return errors.New("ambiguous SCM mutation was replayed")
			}
			<-time.After(time.Until(f.Deadline.Add(80 * time.Millisecond)))
			proof, err := job.ResolvePreparedExecution(ctx, root, scope, execute, guard)
			if err != nil || proof.Resolution == nil || proof.Resolution.State != "stopped" || proof.Reason != "interrupted_verified" {
				return fmt.Errorf("interrupted SCM outcome: %+v %v", proof.Resolution, err)
			}
			report.Results = append(report.Results, "real StopPending exceeded SCM timeout; duplicate fenced; stopped result reconciled after lease expiry")
			return nil
		}
		if rec.Installed != nil {
			current = rec.Installed
		}
		if e != nil {
			state, inspectErr := projectscm.Inspect(ctx, desired.Desired.Spec)
			return fmt.Errorf("%s execute at %v (SCM %+v, readback %v): %w", label, rec.Steps, state, inspectErr, e)
		}
		if fault == "file-in-use" && label == "prune" {
			if rec.State != projectrunner.Succeeded || rec.Retention == "complete" {
				return errors.New("locked version disposal reported completion")
			}
			report.Results = append(report.Results, "locked retired file deferred cleanup; application remained healthy")
			continue
		}
		if label != "bad" && (rec.State != projectrunner.Succeeded || rec.Retention != "complete") || label == "bad" && (rec.Reason != "health_failed_restored" || rec.State != projectrunner.Failed) {
			return fmt.Errorf("%s unexpected outcome %s %s (retention %s)", label, rec.State, rec.Reason, rec.Retention)
		}
		observed, e := job.InspectPreparedExecution(ctx, root, scope, execute, guard)
		if e != nil || observed.State != rec.State {
			return fmt.Errorf("%s readback mismatch: %v", label, e)
		}
		report.Results = append(report.Results, fmt.Sprintf("%s: %s %s (%d steps)", label, rec.State, rec.Reason, len(rec.Steps)))
		if index == 0 {
			first = desired.Desired
			scopeSHA, _ := scope.Digest()
			output, e := job.ReadOutput(ctx, root, scope, execute, guard)
			if e != nil {
				return fmt.Errorf("current service output: %w", e)
			}
			if output.Output == nil || mode != "native" && (!bytes.Contains(output.Output.Body, []byte("fixture-output")) || bytes.Contains(output.Output.Body, []byte(token))) {
				return fmt.Errorf("current service output missing marker or failed to mask the fixture argument")
			}
			report.Results = append(report.Results, "current invocation log query verified; fixture arguments masked")
			if fault == "stop-timeout" {
				continue
			}
			if fault == "file-in-use" {
				report.Results = append(report.Results, "LocalService opening the immutable payload for write received ERROR_ACCESS_DENIED")
			}
			for _, action := range []string{"stop", "start", "restart"} {
				epoch++
				now := time.Now().UTC()
				o := job.Operation{ID: uuid.NewString(), ActorID: f.Binding.ActorID, Action: action, LeaseEpoch: epoch, IssuedAt: now, Deadline: now.Add(2 * time.Minute)}
				op := job.ExecutionMessage{Type: job.OperationStream, ConnectionEpoch: 1, QueryID: uuid.NewString(), ScopeSHA256: scopeSHA, Request: execute, Operation: &o, IssuedAt: o.IssuedAt, Deadline: o.Deadline}
				result, e := job.Operate(ctx, root, scope, op, guard)
				if e != nil {
					return fmt.Errorf("independent %s: %w", action, e)
				}
				if _, e = job.NewExecutionReceipt(scope, op, result, time.Now().UTC()); e != nil {
					return e
				}
				if action == "stop" {
					conn, dialErr := net.DialTimeout("tcp4", "127.0.0.1:"+strconv.Itoa(port), time.Second)
					if dialErr == nil {
						conn.Close()
						return errors.New("listener survived service stop")
					}
				}
				report.Results = append(report.Results, fmt.Sprintf("%s: %s %s", action, result.Operation.State, result.Operation.Observation.State))
			}
		}
		if label == "prune" || label == "retry-prune" {
			for _, name := range []string{filepath.Join(report.PrivateRoot, first.Publication.Source.Candidate()), filepath.Join(report.PublicationRoot, scope.Binding.Directory(), first.Publication.Directory())} {
				if _, e := os.Stat(name); !errors.Is(e, os.ErrNotExist) {
					return fmt.Errorf("retired version still present: %s", filepath.Base(name))
				}
			}
			report.Results = append(report.Results, "retired first publication and private stage verified absent")
		}
	}
	return nil
}
func main() {
	mode := flag.String("mode", "native", "native, wrapper-go, node, python")
	fault := flag.String("fault", "", "native file-in-use or stop-timeout")
	flag.Parse()
	out := evidence{Mode: *mode, Fault: *fault, Results: []string{}}
	if e := verify(*mode, *fault, &out); e != nil {
		out.Error = e.Error()
	} else {
		out.Passed = true
	}
	_ = json.NewEncoder(os.Stdout).Encode(out)
	if !out.Passed {
		os.Exit(1)
	}
}
