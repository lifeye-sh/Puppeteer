package agent

import (
	"context"
	"errors"
	"github.com/hashicorp/yamux"
	"io"
	"os"
	"path/filepath"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectservicejob"
	"runtime"
	"strings"
	"time"
)

type ServiceUnit struct {
	Root  string                  `json:"root"`
	Scope projectservicejob.Scope `json:"scope"`
}

func (c Config) validateServiceUnits() error {
	if len(c.ServiceUnits) > 16 {
		return errors.New("too many service deployment units")
	}
	if len(c.ServiceUnits) > 0 && (runtime.GOOS != "linux" || !validProbeAsset(c.ProbeAssetID) || !validProbeAsset(c.AgentID)) {
		return errors.New("service deployment requires a bound Linux agent")
	}
	units := map[string]bool{}
	roots := []string{}
	for _, u := range c.FileUnits {
		units[u.UnitID] = true
		roots = append(roots, u.Root)
	}
	overlaps := func(a, b string) bool {
		return a == b || strings.HasPrefix(a, b+string(filepath.Separator)) || strings.HasPrefix(b, a+string(filepath.Separator))
	}
	for _, u := range c.ServiceUnits {
		s := u.Scope
		if s.Validate() != nil || s.Owner.TargetID != c.ProbeAssetID || s.Owner.RunnerID != c.AgentID || units[s.Owner.UnitID] || !filepath.IsAbs(u.Root) || filepath.Clean(u.Root) != u.Root || u.Root == "/" || len(u.Root) > 2048 || strings.ContainsRune(u.Root, 0) || overlaps(u.Root, s.PublicationParent) {
			return errors.New("invalid service deployment unit")
		}
		for _, root := range roots {
			if overlaps(root, u.Root) || overlaps(root, s.PublicationParent) {
				return errors.New("overlapping service deployment roots")
			}
		}
		units[s.Owner.UnitID] = true
		roots = append(roots, u.Root, s.PublicationParent)
	}
	return nil
}
func InitServiceUnits(ctx context.Context, c Config) error {
	if err := c.validateServiceUnits(); err != nil {
		return err
	}
	if len(c.ServiceUnits) == 0 {
		return errors.New("no service deployment units configured")
	}
	for _, u := range c.ServiceUnits {
		if err := os.Mkdir(u.Root, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		st, err := os.Lstat(u.Root)
		if err != nil {
			return err
		}
		if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return errors.New("service root must be a real private directory")
		}
		root, err := os.OpenRoot(u.Root)
		if err != nil {
			return err
		}
		_, err = projectservicejob.Init(ctx, root, u.Scope)
		closeErr := root.Close()
		if err != nil || closeErr != nil {
			return errors.Join(err, closeErr)
		}
	}
	return nil
}
func (c Config) inspectServiceRoots(ctx context.Context) error {
	for _, u := range c.ServiceUnits {
		root, err := os.OpenRoot(u.Root)
		if err != nil {
			return err
		}
		_, err = projectservicejob.Inspect(ctx, root, u.Scope)
		closeErr := root.Close()
		if err != nil || closeErr != nil {
			return errors.Join(err, closeErr)
		}
	}
	return nil
}
func (c Config) serviceUnit(q projectservicejob.Request) (ServiceUnit, error) {
	if c.validateServiceUnits() != nil {
		return ServiceUnit{}, projectrunner.ErrDenied
	}
	for _, u := range c.ServiceUnits {
		if u.Scope.Owner.ProjectID == q.Files.Binding.ProjectID && u.Scope.Owner.UnitID == q.Files.UnitID {
			if err := q.Validate(u.Scope); err != nil {
				return u, err
			}
			return u, nil
		}
	}
	return ServiceUnit{}, projectrunner.ErrDenied
}
func serveServiceStream(ctx context.Context, stream *yamux.Stream, epoch int64, c Config, attempts *probeAttempts, raw []byte) {
	m, err := projectservicejob.DecodeMessage(raw)
	if err != nil || m.ConnectionEpoch != epoch {
		return
	}
	unit, err := c.serviceUnit(m.Request)
	if err != nil {
		return
	}
	scopeDigest, err := unit.Scope.Digest()
	if err != nil || scopeDigest != m.ScopeSHA256 {
		return
	}
	if !attempts.claimFile() {
		return
	}
	defer attempts.releaseFile()
	q := m.Request.Files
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
	environment := make([]byte, int(m.Request.EnvironmentSize))
	defer clear(environment)
	if _, err = io.ReadFull(stream, environment); err != nil {
		return
	}
	if m.Request.VerifyEnvironment(environment) != nil {
		return
	}
	done := make(chan struct{})
	go func() { defer close(done); var extra [1]byte; _, _ = stream.Read(extra[:]); cancel() }()
	defer func() { stream.Close(); <-done }()
	root, err := os.OpenRoot(unit.Root)
	if err != nil {
		return
	}
	defer root.Close()
	record, err := projectservicejob.ExecuteWithEnvironment(life, root, unit.Scope, m.Request, data, environment, func(c context.Context) error {
		if e := c.Err(); e != nil {
			return e
		}
		return q.Authorize(time.Now().UTC(), grant)
	})
	if err != nil || life.Err() != nil {
		return
	}
	receipt, err := record.Receipt(unit.Scope)
	if err != nil {
		return
	}
	_ = projectrunner.WriteProbeFrame(stream, receipt)
}
