package projecttaskoutput

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/artifactzip"
	"puppeteer/backend/internal/platform/fault"
)

const MaxArchiveBytes = 17 << 20
const MaxStreamBytes = 64 << 10

type StreamInfo struct {
	Bytes         int64 `json:"bytes"`
	CapturedBytes int   `json:"capturedBytes"`
	Truncated     bool  `json:"truncated"`
}

type Receipt struct {
	Format           string     `json:"format"`
	Source           string     `json:"source"`
	PlanID           string     `json:"planId"`
	SnapshotSHA256   string     `json:"snapshotSha256"`
	DefinitionSHA256 string     `json:"definitionSha256"`
	RunID            string     `json:"runId"`
	StartedAt        time.Time  `json:"startedAt"`
	FinishedAt       time.Time  `json:"finishedAt"`
	Status           string     `json:"status"`
	Reason           string     `json:"reason,omitempty"`
	ExitCode         *int       `json:"exitCode,omitempty"`
	Stdout           StreamInfo `json:"stdout"`
	Stderr           StreamInfo `json:"stderr"`
	Files            []File     `json:"files"`
	Missing          []string   `json:"missing,omitempty"`
	Stale            []string   `json:"stale,omitempty"`
	Collection       string     `json:"collection"`
}

func validStream(info StreamInfo, size int) bool {
	return size >= 0 && info.Bytes >= 0 && int64(size) == min(int64(MaxStreamBytes), info.Bytes) && info.CapturedBytes == size && info.Truncated == (info.Bytes > int64(size))
}

// InspectArchive binds operator-submitted evidence to its frozen result contract.
// It never extracts paths or treats a receipt as proof of a trusted deployment.
func InspectArchive(ctx context.Context, data []byte, planID, snapshot string, contract Contract) (Receipt, error) {
	var r Receipt
	if len(data) > MaxArchiveBytes || !ValidNames(contract.RequiredFiles) || !artifactzip.BoundedDirectory(data, MaxFiles+3) {
		return r, fault.Invalid
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || !localHeadersMatch(data, z.File) {
		return r, fault.Invalid
	}
	streams := map[string]int{}
	found := map[string]File{}
	seen := map[string]bool{}
	var resultSize int64
	for _, f := range z.File {
		if err := ctx.Err(); err != nil {
			return r, err
		}
		if seen[f.Name] || !f.Mode().IsRegular() || f.Flags&1 != 0 || (f.Method != zip.Store && f.Method != zip.Deflate) {
			return r, fault.Invalid
		}
		seen[f.Name] = true
		limit := MaxStreamBytes
		if f.Name == "receipt.json" {
			limit = 256 << 10
		}
		name, isResult := strings.CutPrefix(f.Name, "results/")
		if isResult {
			if !slices.Contains(contract.RequiredFiles, name) {
				return r, fault.Invalid
			}
			limit = MaxFileBytes
		} else if f.Name != "receipt.json" && f.Name != "stdout.log" && f.Name != "stderr.log" {
			return r, fault.Invalid
		}
		if f.UncompressedSize64 > uint64(limit) {
			return r, fault.Invalid
		}
		rc, err := f.Open()
		if err != nil {
			return r, fault.Invalid
		}
		bounded := io.LimitReader(rc, int64(limit+1))
		var n int64
		switch {
		case isResult:
			sum := sha256.New()
			n, err = io.Copy(sum, bounded)
			resultSize += n
			found[name] = File{Path: name, Size: n, SHA256: hex.EncodeToString(sum.Sum(nil))}
		case f.Name == "receipt.json":
			var body []byte
			body, err = io.ReadAll(bounded)
			n = int64(len(body))
			if err == nil {
				d := json.NewDecoder(bytes.NewReader(body))
				d.DisallowUnknownFields()
				if d.Decode(&r) != nil || d.Decode(new(any)) != io.EOF {
					err = fault.Invalid
				}
			}
		default:
			n, err = io.Copy(io.Discard, bounded)
			streams[f.Name] = int(n)
		}
		closeErr := rc.Close()
		if err != nil || closeErr != nil || n != int64(f.UncompressedSize64) || resultSize > MaxTotalBytes {
			return r, fault.Invalid
		}
	}
	if !seen["receipt.json"] || !seen["stdout.log"] || !seen["stderr.log"] ||
		!validStream(r.Stdout, streams["stdout.log"]) || !validStream(r.Stderr, streams["stderr.log"]) ||
		r.Format != "nt-local-task-result-v1" || r.Source != "local-process" || r.PlanID != planID || r.SnapshotSHA256 != snapshot ||
		len(r.DefinitionSHA256) != 64 || r.DefinitionSHA256 != strings.ToLower(r.DefinitionSHA256) || r.StartedAt.IsZero() ||
		r.FinishedAt.Before(r.StartedAt) || r.StartedAt.Year() < 1 || r.FinishedAt.Year() > 9999 {
		return r, fault.Invalid
	}
	if _, err := hex.DecodeString(r.DefinitionSHA256); err != nil {
		return r, fault.Invalid
	}
	id, err := uuid.Parse(r.RunID)
	if err != nil || id == uuid.Nil || id.String() != r.RunID {
		return r, fault.Invalid
	}
	if !slices.Contains([]string{"succeeded", "failed", "timed_out", "canceled", "unknown"}, r.Status) ||
		!slices.Contains([]string{"", "start_failed", "signal", "exit_code", "no_exit_status", "cleanup_failed", "required_files"}, r.Reason) ||
		!slices.Contains([]string{"complete", "failed", "skipped"}, r.Collection) || r.Files == nil || len(r.Files) != len(found) {
		return r, fault.Invalid
	}
	names := make([]string, 0, len(contract.RequiredFiles))
	for _, f := range r.Files {
		if got, ok := found[f.Path]; !ok || got != f {
			return r, fault.Invalid
		}
		names = append(names, f.Path)
	}
	names = append(names, r.Missing...)
	names = append(names, r.Stale...)
	if !ValidNames(names) {
		return r, fault.Invalid
	}
	if r.Collection == "complete" {
		if len(names) != len(contract.RequiredFiles) {
			return r, fault.Invalid
		}
		for _, name := range names {
			if !slices.Contains(contract.RequiredFiles, name) {
				return r, fault.Invalid
			}
		}
	} else if len(names) != 0 {
		return r, fault.Invalid
	}
	if r.ExitCode != nil && (*r.ExitCode < 0 || uint64(*r.ExitCode) > 0xffffffff) {
		return r, fault.Invalid
	}
	if r.Status == "succeeded" && (r.Reason != "" || r.ExitCode == nil || !slices.Contains(contract.SuccessExitCodes, ExitCode(*r.ExitCode)) ||
		r.Collection != "complete" || len(r.Missing)+len(r.Stale) != 0) {
		return r, fmt.Errorf("%w: receipt contradicts the result contract", fault.Invalid)
	}
	return r, nil
}
