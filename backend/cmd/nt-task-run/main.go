// nt-task-run collects one explicitly invoked local Linux task and its results.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projecttaskoutput"
)

type loadedDefinition struct {
	projecttaskoutput.Definition
	fileSHA256       string
	executableSHA256 string
}

func loadDefinition(name string) (loadedDefinition, error) {
	var d loadedDefinition
	file, err := openDefinition(name)
	if err != nil {
		return d, err
	}
	defer file.Close()
	// JSON escaping can expand both the 64 KiB argument list and the
	// portable result paths beyond their byte length in the saved config.
	const limit = 1 << 20
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return d, errors.New("expected a regular task definition of at most 1 MiB")
	}
	limited := &io.LimitedReader{R: file, N: limit + 1}
	hash := sha256.New()
	decoder := json.NewDecoder(io.TeeReader(limited, hash))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&d.Definition); err != nil {
		return d, fmt.Errorf("invalid task definition: %w", err)
	}
	if decoder.Decode(new(json.RawMessage)) != io.EOF || limited.N == 0 {
		return d, errors.New("expected exactly one bounded task definition")
	}
	d.fileSHA256 = hex.EncodeToString(hash.Sum(nil))
	planID, err := uuid.Parse(d.PlanID)
	digest, digestErr := hex.DecodeString(d.SnapshotSHA256)
	if err != nil || planID == uuid.Nil || planID.String() != d.PlanID || digestErr != nil || len(digest) != 32 || strings.ToLower(d.SnapshotSHA256) != d.SnapshotSHA256 {
		return d, errors.New("invalid plan identifier or snapshot digest")
	}
	p := d.Process
	if d.Format != projecttaskoutput.DefinitionFormat || d.TargetOS != runtime.GOOS || d.TargetArch != runtime.GOARCH || !d.TaskResult.Valid(d.TargetOS) ||
		!filepath.IsAbs(p.Executable) || !filepath.IsAbs(p.WorkingDirectory) || p.Arguments == nil || len(p.Arguments) > 64 ||
		p.RunTimeoutSeconds < 1 || p.RunTimeoutSeconds > 86400 || p.StopTimeoutSeconds < 1 || p.StopTimeoutSeconds > 600 {
		return d, errors.New("unsupported task definition, target architecture or result conditions")
	}
	return d, nil
}

func run(ctx context.Context, args []string, output io.Writer) (int, error) {
	if len(args) > 0 {
		switch args[0] {
		case "enroll":
			return bindingEnroll(ctx, args[1:], output)
		case "tick":
			return bindingTick(ctx, args[1:], output)
		case "init-directory":
			if len(args) != 2 || !filepath.IsAbs(args[1]) {
				return 2, errors.New("init-directory requires a new absolute directory path")
			}
			if err := createTaskDirectory(args[1]); err != nil {
				return 2, err
			}
			return 0, nil
		case "uninstall-schedule":
			return uninstallTaskSchedule(ctx, args[1:], output)
		case "install-schedule":
			return installTaskSchedule(ctx, args[1:], output)
		}
	}
	flags := flag.NewFlagSet("nt-task-run", flag.ContinueOnError)
	flags.SetOutput(output)
	def := flags.String("definition", "", "local task definition downloaded from the frozen plan")
	out := flags.String("out", "", "new result ZIP outside the task working directory")
	flags.Usage = func() {
		fmt.Fprintln(output, "Usage: nt-task-run -definition plan.json -out result.zip -- /absolute/program [arguments]")
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, nil
		}
		return 2, err
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		return 2, projectprocess.ErrUnsupported
	}
	if *def == "" || *out == "" || flags.NArg() == 0 {
		flags.Usage()
		return 2, errors.New("a definition, output ZIP and explicit command are required")
	}
	d, err := loadDefinition(*def)
	if err != nil {
		return 2, err
	}
	p := d.Process
	if flags.Arg(0) != p.Executable || !slices.Equal(flags.Args()[1:], p.Arguments) {
		return 2, errors.New("local command or arguments differ from the frozen task")
	}
	return executeLocalTask(ctx, d, *out, "", output)
}

func executeLocalTask(ctx context.Context, d loadedDefinition, out, runID string, output io.Writer) (int, error) {
	p := d.Process
	cwd, err := os.Getwd()
	if err != nil {
		return 2, err
	}
	work, err := os.OpenRoot(cwd)
	if err != nil {
		return 2, err
	}
	defer work.Close()
	dir, err := work.Open(".")
	if err != nil {
		return 2, err
	}
	defer dir.Close()
	releaseLock, err := acquireWorkingDirectory(work, dir, p.WorkingDirectory)
	if err != nil {
		return 2, err
	}
	defer releaseLock()
	baseline, err := projecttaskoutput.Prepare(work, d.TaskResult.RequiredFiles)
	if err != nil {
		return 2, fmt.Errorf("required result paths: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return 2, err
	}
	dest, err := reserveArchive(out, p.WorkingDirectory)
	if err != nil {
		return 2, fmt.Errorf("reserve result ZIP: %w", err)
	}
	defer dest.close()

	var stdout, stderr capturedStream
	started := time.Now().UTC()
	taskCtx, cancel := context.WithTimeout(ctx, time.Duration(p.RunTimeoutSeconds)*time.Second)
	result := projectprocess.RunTask(taskCtx, work, projectprocess.Spec{
		Executable: p.Executable, ExpectedExecutableSHA256: d.executableSHA256, Arguments: p.Arguments, Environment: []string{},
		StartTimeout: time.Second, StopTimeout: time.Duration(p.StopTimeoutSeconds) * time.Second,
		Health: projectprocess.Health{Kind: "none"},
	}, &stdout, &stderr)
	finished := time.Now().UTC()
	cancel()
	report := makeReport(d, result, started, finished, &stdout, &stderr)
	if runID != "" {
		report.RunID = runID
	}
	archive, err := resultArchive(work, baseline, &report, &stdout, &stderr)
	if err == nil {
		err = dest.publish(archive)
	}
	if err != nil {
		return 2, fmt.Errorf("task may have run; check the result ZIP and its .pending file before retrying: %w", err)
	}
	fmt.Fprintf(output, "%s  %s\n", report.Status, out)
	if report.Status != "succeeded" {
		return 1, nil
	}
	return 0, nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code, err := run(ctx, os.Args[1:], os.Stderr)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(code)
}
