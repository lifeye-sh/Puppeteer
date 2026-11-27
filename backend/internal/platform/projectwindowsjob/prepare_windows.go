//go:build windows

package projectwindowsjob

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"puppeteer/backend/internal/platform/projectscm"
	"runtime"

	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectwrapper"
	"puppeteer/backend/internal/platform/winprivate"
)

const preparationName = "windows-service-preparation.json"

type preparationDisk struct {
	tree  *winprivate.MachineTree
	scope Scope
}

func (s preparationDisk) loadPreparation() (Preparation, error) {
	var p Preparation
	raw, e := s.tree.ReadFile(preparationName, maxJournalBytes)
	if e != nil {
		return p, e
	}
	if json.Unmarshal(raw, &p) != nil {
		return p, ErrInvalid
	}
	canonical, _ := json.Marshal(p)
	if !bytes.Equal(raw, canonical) || p.validate(s.scope) != nil {
		return p, ErrInvalid
	}
	if e = s.tree.SyncFile(preparationName); e != nil {
		return p, errors.Join(ErrUnknown, e)
	}
	if e = s.tree.Sync(); e != nil {
		return p, errors.Join(ErrUnknown, e)
	}
	return p, nil
}
func (s preparationDisk) savePreparation(p Preparation) error {
	if e := p.validate(s.scope); e != nil {
		return e
	}
	raw, e := json.Marshal(p)
	if e != nil || len(raw) > maxJournalBytes {
		return ErrInvalid
	}
	if e = s.tree.ReplaceFile(preparationName, raw); e != nil {
		return errors.Join(ErrUnknown, e)
	}
	return nil
}

// Prepare builds a release under the same local execution lock as Execute.
// The private journal and public unit/wrapper must already be locally provisioned.
// It never installs or starts a service. Unknown preparation blocks future writes.
func Prepare(ctx context.Context, root *os.Root, s Scope, q PrepareRequest, data []byte, authorize func(context.Context) error) (Request, error) {
	if q.Validate(s) != nil || q.Files.Platform.Architecture != runtime.GOARCH || authorize == nil {
		return Request{}, ErrInvalid
	}
	ctx, cancel := context.WithDeadline(ctx, q.Files.Deadline)
	defer cancel()
	tree, e := winprivate.OpenMachineTree(root)
	if e != nil {
		return Request{}, e
	}
	defer tree.Close()
	lock, e := tree.Lock(ctx, "execution.lock")
	if e != nil {
		return Request{}, e
	}
	defer lock.Close()
	return prepare(ctx, s, q, data, diskStore{tree, s}, preparationDisk{tree, s}, nativePreparation{root, s}, authorize)
}

type nativePreparation struct {
	root  *os.Root
	scope Scope
}

func (d nativePreparation) Check(ctx context.Context) error {
	if e := verifyReservedScope(ctx, d.scope); e != nil {
		return e
	}
	root, e := os.OpenRoot(d.scope.PublicationRoot)
	if e != nil {
		return e
	}
	defer root.Close()
	base, e := winprivate.OpenPublicationRoot(root)
	if e != nil {
		return e
	}
	defer base.Close()
	unit, e := base.OpenUnit(d.scope.Binding.Directory(), d.scope.Binding.ReaderSID)
	if e != nil {
		return e
	}
	defer unit.Close()
	raw, e := unit.ReadFile(".binding.json", 4096)
	if e != nil {
		return e
	}
	want, _ := json.Marshal(d.scope.Binding)
	if !bytes.Equal(raw, want) {
		return ErrConflict
	}
	if d.scope.NativeExecutable != "" {
		return ctx.Err()
	}
	binary, e := unit.ReadFile("nt-app-runner.exe", projectwrapper.MaxExecutableBytes)
	if e != nil {
		return e
	}
	hash := sha256.Sum256(binary)
	if hex.EncodeToString(hash[:]) != d.scope.WrapperSHA256 {
		return ErrConflict
	}
	return ctx.Err()
}
func (d nativePreparation) Stage(ctx context.Context, in projectfiles.Input, data []byte) (projectfiles.Receipt, error) {
	return projectfiles.Stage(ctx, d.root, in, data)
}
func (d nativePreparation) Publish(ctx context.Context, c projectfiles.Receipt) (projectpublish.WindowsReceipt, error) {
	root, e := os.OpenRoot(d.scope.PublicationRoot)
	if e != nil {
		return projectpublish.WindowsReceipt{}, e
	}
	defer root.Close()
	return projectpublish.PublishWindows(ctx, root, d.root, d.scope.Binding, c)
}
func (d nativePreparation) Configure(ctx context.Context, p projectpublish.WindowsReceipt, program projectwrapper.Program, health projectprocess.Health) (Version, error) {
	root, e := os.OpenRoot(d.scope.PublicationRoot)
	if e != nil {
		return Version{}, e
	}
	defer root.Close()
	files, e := projectpublish.VerifyWindows(ctx, root, p)
	if e != nil {
		return Version{}, e
	}
	if d.scope.NativeExecutable != "" {
		spec := nativeSpec(d.scope, p, program.Arguments)
		def, e := projectscm.Render(spec)
		if e != nil {
			return Version{}, e
		}
		v := Version{Spec: spec, Publication: p, ConfigSHA256: def.Receipt.SHA256, Health: health}
		return v, v.validate(d.scope)
	}
	config := projectwrapper.Config{Version: 1, Binding: d.scope.Binding, Name: d.scope.Name, Publication: p, Files: files, Executable: program.Executable, WorkingDirectory: program.WorkingDirectory, Arguments: program.Arguments, Environment: program.Environment, MaxProcesses: program.MaxProcesses}
	path, hash, e := projectwrapper.PublishConfig(ctx, root, config)
	if e != nil {
		return Version{}, e
	}
	definition, e := config.Definition(d.scope.WrapperExecutable, path, d.scope.Account)
	if e != nil {
		return Version{}, e
	}
	v := Version{Spec: definition.Spec, Publication: p, ConfigSHA256: hash, Health: health}
	if e = v.validate(d.scope); e != nil {
		return Version{}, e
	}
	return v, nil
}
func (d nativePreparation) Verify(ctx context.Context, v Version) error {
	return (nativeDriver{d.scope}).Verify(ctx, v)
}
