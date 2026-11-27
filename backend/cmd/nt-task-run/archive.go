package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projecttaskoutput"
)

const maxStream = projecttaskoutput.MaxStreamBytes

type capturedStream struct {
	data  bytes.Buffer
	total int64
}

func (s *capturedStream) Write(data []byte) (int, error) {
	s.total += int64(len(data))
	s.data.Write(data[:min(len(data), maxStream-s.data.Len())])
	return len(data), nil
}

type streamInfo = projecttaskoutput.StreamInfo

func (s *capturedStream) info() streamInfo {
	return streamInfo{Bytes: s.total, CapturedBytes: s.data.Len(), Truncated: s.total > int64(s.data.Len())}
}

type receipt = projecttaskoutput.Receipt

func makeReport(d loadedDefinition, result projectprocess.Result, start, finish time.Time, stdout, stderr *capturedStream) receipt {
	r := receipt{Format: "nt-local-task-result-v1", Source: "local-process", PlanID: d.PlanID,
		SnapshotSHA256: d.SnapshotSHA256, DefinitionSHA256: d.fileSHA256, RunID: uuid.NewString(), StartedAt: start, FinishedAt: finish,
		Status: "failed", Files: []projecttaskoutput.File{}, Stdout: stdout.info(), Stderr: stderr.info(), Collection: "skipped"}
	if result.ExitCode >= 0 {
		r.ExitCode = &result.ExitCode
	}
	switch {
	case errors.Is(result.Err, projectprocess.ErrCleanup):
		r.Status, r.Reason = "unknown", "cleanup_failed"
	case errors.Is(result.Err, context.DeadlineExceeded):
		r.Status = "timed_out"
	case errors.Is(result.Err, context.Canceled):
		r.Status = "canceled"
	case errors.Is(result.Err, projectprocess.ErrSignaled):
		r.Reason = "signal"
	case result.Err != nil:
		r.Reason = "start_failed"
	case result.ExitCode < 0:
		r.Status, r.Reason = "unknown", "no_exit_status"
	case !slices.Contains(d.TaskResult.SuccessExitCodes, projecttaskoutput.ExitCode(result.ExitCode)):
		r.Reason = "exit_code"
	default:
		r.Status = "succeeded"
	}
	return r
}

func resultArchive(work *os.Root, baseline *projecttaskoutput.Baseline, r *receipt, stdout, stderr *capturedStream) ([]byte, error) {
	var data bytes.Buffer
	z := zip.NewWriter(&data)
	if r.Status != "unknown" && r.Reason != "start_failed" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		files, missing, stale, err := baseline.Collect(ctx, z, work)
		cancel()
		if err != nil {
			// A ZIP entry can already contain part of an unsafe or changing file.
			// Rebuild the diagnostic archive without any collected files.
			_ = z.Close()
			data.Reset()
			z = zip.NewWriter(&data)
			r.Collection = "failed"
		} else {
			r.Collection, r.Missing, r.Stale = "complete", missing, stale
			r.Files = append(r.Files, files...)
		}
		if r.Status == "succeeded" && (err != nil || len(missing) != 0 || len(stale) != 0) {
			r.Status, r.Reason = "failed", "required_files"
		}
	}
	for _, stream := range []struct {
		name string
		data []byte
	}{{"stdout.log", stdout.data.Bytes()}, {"stderr.log", stderr.data.Bytes()}} {
		entry, err := z.Create(stream.name)
		if err != nil {
			return nil, err
		}
		if _, err := entry.Write(stream.data); err != nil {
			return nil, err
		}
	}
	entry, err := z.Create("receipt.json")
	if err != nil {
		return nil, err
	}
	if err := json.NewEncoder(entry).Encode(r); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return data.Bytes(), nil
}

// A pending file claims this output name before the process starts. If the
// runner dies, an unattended retry with the same name cannot repeat its work.
type destination struct {
	root *os.Root
	dir  *os.File
	file *os.File
	name string
}

func reserveArchive(out, work string) (*destination, error) {
	name := filepath.Base(out)
	if !strings.HasSuffix(name, ".zip") || name == ".zip" {
		return nil, errors.New("choose a new .zip output file")
	}
	parent, err := filepath.Abs(filepath.Dir(out))
	if err != nil {
		return nil, err
	}
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		return nil, err
	}
	work, err = filepath.EvalSymlinks(work)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(work, parent)
	if err != nil || rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return nil, errors.New("store the result archive outside the task working directory")
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return nil, err
	}
	dir, err := root.Open(".")
	if err != nil {
		root.Close()
		return nil, err
	}
	file, err := createResultFile(root, name+".pending")
	if err != nil {
		dir.Close()
		root.Close()
		return nil, fmt.Errorf("cannot reserve result archive: %w", err)
	}
	// Check the final name while holding our reservation. A different task
	// in another working directory may just have finished using this name.
	if _, err = root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		err = errors.New("result archive already exists or is inaccessible")
	} else {
		err = syncArchiveDirectory(dir)
	}
	if err != nil {
		file.Close()
		_ = root.Remove(name + ".pending")
		dir.Close()
		root.Close()
		return nil, err
	}
	return &destination{root: root, dir: dir, file: file, name: name}, nil
}

func (d *destination) close() {
	d.file.Close()
	d.dir.Close()
	d.root.Close()
}

func (d *destination) publish(data []byte) error {
	if _, err := d.file.Write(data); err != nil {
		return err
	}
	if err := d.file.Sync(); err != nil {
		return err
	}
	if err := d.file.Close(); err != nil {
		return err
	}
	if err := publishWithoutReplacement(d.dir, d.name+".pending", d.name); err != nil {
		return err
	}
	return syncArchiveDirectory(d.dir)
}
