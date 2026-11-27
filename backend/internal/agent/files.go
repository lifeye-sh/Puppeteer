package agent

import (
	"context"
	"errors"
	"github.com/hashicorp/yamux"
	"io"
	"os"
	"path/filepath"
	"puppeteer/backend/internal/platform/projectcompose"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectiis"
	"puppeteer/backend/internal/platform/projectiisjob"
	"puppeteer/backend/internal/platform/projectrunner"
	"runtime"
	"strings"
	"time"
)

// Each root is explicitly provisioned locally and never supplied by a network
// request. This is a write opt-in, separate from the read-only probe binding.
type FileUnit struct {
	IIS       *projectiis.Scope      `json:"iis,omitempty"`
	Compose   *projectcompose.Client `json:"compose,omitempty"`
	ProjectID string                 `json:"projectId"`
	UnitID    string                 `json:"unitId"`
	Root      string                 `json:"root"`
}

// InitFileUnits is a local operator command. It is never called from a stream.
// Existing nonempty or differently owned roots are rejected by the journal.
func InitFileUnits(ctx context.Context, c Config) error {
	if err := c.validateFileUnits(); err != nil {
		return err
	}
	if len(c.FileUnits) == 0 {
		return errors.New("no file deployment units configured")
	}
	if runtime.GOOS == "windows" {
		return errors.New("provision IIS with --provision-windows-units")
	}
	for _, u := range c.FileUnits {
		if err := os.Mkdir(u.Root, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		st, err := os.Lstat(u.Root)
		if err != nil {
			return err
		}
		if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return errors.New("file unit root must be a real private directory")
		}
		root, err := os.OpenRoot(u.Root)
		if err != nil {
			return err
		}
		_, err = projectfilejob.Init(ctx, root, projectfilejob.Owner{ProjectID: u.ProjectID, UnitID: u.UnitID, TargetID: c.ProbeAssetID, RunnerID: c.AgentID})
		closeErr := root.Close()
		if err != nil || closeErr != nil {
			return errors.Join(err, closeErr)
		}
	}
	return nil
}
func (c Config) inspectFileRoots(ctx context.Context) error {
	for _, u := range c.FileUnits {
		root, err := os.OpenRoot(u.Root)
		if err != nil {
			return err
		}
		owner := projectfilejob.Owner{ProjectID: u.ProjectID, UnitID: u.UnitID, TargetID: c.ProbeAssetID, RunnerID: c.AgentID}
		if u.IIS != nil {
			err = projectiisjob.Check(ctx, root, owner, *u.IIS, false)
		} else {
			_, err = projectfilejob.Inspect(ctx, root, owner)
		}
		closeErr := root.Close()
		if err != nil || closeErr != nil {
			return errors.Join(err, closeErr)
		}
	}
	return nil
}

func (c Config) validateFileUnits() error {
	if len(c.FileUnits) > 16 {
		return errors.New("too many file deployment units")
	}
	if len(c.FileUnits) > 0 && (!validProbeAsset(c.ProbeAssetID) || !validProbeAsset(c.AgentID)) {
		return errors.New("file deployment requires a bound agent")
	}
	units, roots := map[string]bool{}, map[string]bool{}
	for _, u := range c.FileUnits {
		if u.Compose != nil && !u.Compose.ValidLocalLinux() {
			return errors.New("invalid local Compose client")
		}
		if u.IIS != nil {
			if _, err := u.IIS.Digest(); runtime.GOOS != "windows" || err != nil || u.Compose != nil || u.IIS.Site.Identity.ProjectID != u.ProjectID || u.IIS.Site.Identity.UnitID != u.UnitID || !projectiis.IndependentRoots(u.Root, u.IIS.Site.PhysicalPath) {
				return errors.New("invalid local IIS publication scope")
			}
			for previous := range roots {
				if !projectiis.IndependentRoots(previous, u.Root) || !projectiis.IndependentRoots(previous, u.IIS.Site.PhysicalPath) {
					return errors.New("overlapping IIS deployment roots")
				}
			}
			roots[u.IIS.Site.PhysicalPath] = true
		} else if runtime.GOOS != "linux" {
			return errors.New("file and Compose units require Linux")
		}
		if !validProbeAsset(u.ProjectID) || !validProbeAsset(u.UnitID) || !filepath.IsAbs(u.Root) || filepath.Clean(u.Root) != u.Root || u.Root == string(filepath.Separator) || len(u.Root) > 2048 || strings.ContainsRune(u.Root, 0) || units[u.UnitID] || roots[u.Root] {
			return errors.New("invalid file deployment unit")
		}
		for root := range roots {
			if strings.HasPrefix(u.Root, root+string(filepath.Separator)) || strings.HasPrefix(root, u.Root+string(filepath.Separator)) {
				return errors.New("nested file deployment roots")
			}
		}
		units[u.UnitID] = true
		roots[u.Root] = true
	}
	return nil
}
func (c Config) fileUnit(q projectrunner.FileRequest) (FileUnit, projectfilejob.Owner, error) {
	o := projectfilejob.Owner{ProjectID: q.Binding.ProjectID, UnitID: q.UnitID, TargetID: c.ProbeAssetID, RunnerID: c.AgentID}
	if c.validateFileUnits() != nil || q.Binding.TargetID != c.ProbeAssetID || q.Binding.RunnerID != c.AgentID {
		return FileUnit{}, o, projectrunner.ErrDenied
	}
	for _, u := range c.FileUnits {
		if u.ProjectID == q.Binding.ProjectID && u.UnitID == q.UnitID && (q.Compose != nil) == (u.Compose != nil) && (q.IIS != nil) == (u.IIS != nil) {
			if u.IIS != nil {
				hash, e := u.IIS.Digest()
				if e != nil || hash != q.IIS.ScopeSHA256 {
					return FileUnit{}, o, projectrunner.ErrDenied
				}
			}
			return u, o, nil
		}
	}
	return FileUnit{}, o, projectrunner.ErrDenied
}
func (p *probeAttempts) claimFile() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.filesRunning >= 2 {
		return false
	}
	p.filesRunning++
	return true
}
func (p *probeAttempts) releaseFile() { p.mu.Lock(); p.filesRunning--; p.mu.Unlock() }

func serveFileStream(ctx context.Context, stream *yamux.Stream, epoch int64, c Config, attempts *probeAttempts, raw []byte) {
	m, err := projectrunner.DecodeFileMessage(raw)
	if err != nil || m.ConnectionEpoch != epoch {
		return
	}
	unit, o, err := c.fileUnit(m.Request)
	if err != nil {
		return
	}
	if !attempts.claimFile() {
		return
	}
	defer attempts.releaseFile()
	q := m.Request
	digest, err := q.Digest()
	if err != nil {
		return
	}
	grant := projectrunner.FileGrant{Binding: q.Binding, UnitID: q.UnitID, RequestSHA256: digest, Platform: projectrunner.LocalPlatform(), ExpiresAt: q.Deadline}
	if q.Authorize(time.Now().UTC(), grant) != nil {
		return
	}
	life, cancel := context.WithDeadline(ctx, q.Deadline)
	defer cancel()
	stop := context.AfterFunc(life, func() { stream.Close() })
	defer stop()
	_ = stream.SetDeadline(q.Deadline)
	data := make([]byte, int(q.ArtifactSize))
	if _, err = io.ReadFull(stream, data); err != nil {
		return
	}
	defer clear(data)
	// The control plane keeps its write side open while waiting for the result.
	// EOF, disconnect or unexpected trailing bytes cancel the local lease.
	monitorDone := make(chan struct{})
	go func() { defer close(monitorDone); var extra [1]byte; _, _ = stream.Read(extra[:]); cancel() }()
	defer func() { stream.Close(); <-monitorDone }()
	// Opening an initialized root is mandatory; remote requests cannot provision.
	root, err := os.OpenRoot(unit.Root)
	if err != nil {
		return
	}
	defer root.Close()
	if unit.IIS != nil {
		receipt, e := projectiisjob.Execute(life, root, o, *unit.IIS, q, grant, data)
		if e == nil && life.Err() == nil {
			_ = projectrunner.WriteProbeFrame(stream, receipt)
		}
		return
	}
	record, err := projectfilejob.ExecuteRelease(life, root, o, q, grant, data, unit.Compose)
	if err != nil {
		return
	}
	receipt, err := record.ResultReceipt()
	if err != nil || !receipt.ConfirmedAt.IsZero() || life.Err() != nil {
		return
	}
	_ = projectrunner.WriteProbeFrame(stream, receipt)
}
