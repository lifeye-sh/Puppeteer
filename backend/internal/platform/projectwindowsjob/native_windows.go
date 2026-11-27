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
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectscm"
	"puppeteer/backend/internal/platform/projectwrapper"
	"puppeteer/backend/internal/platform/winprivate"
	"reflect"
	"runtime"
)

const journalName = "windows-service-execution.json"

type diskStore struct {
	tree  *winprivate.MachineTree
	scope Scope
}

func (s diskStore) load() (View, error) {
	var v View
	raw, e := s.tree.ReadFile(journalName, maxJournalBytes)
	if e != nil {
		return v, e
	}
	if json.Unmarshal(raw, &v) != nil {
		return v, ErrInvalid
	}
	canonical, _ := json.Marshal(v)
	if !bytes.Equal(raw, canonical) || v.validate(s.scope) != nil {
		return v, ErrInvalid
	}
	if e = s.tree.SyncFile(journalName); e != nil {
		return v, errors.Join(ErrUnknown, e)
	}
	if e = s.tree.Sync(); e != nil {
		return v, errors.Join(ErrUnknown, e)
	}
	return v, nil
}
func (s diskStore) save(v View) error {
	if e := v.validate(s.scope); e != nil {
		return e
	}
	raw, e := json.Marshal(v)
	if e != nil || len(raw) > maxJournalBytes {
		return ErrInvalid
	}
	if e = s.tree.ReplaceFile(journalName, raw); e != nil {
		return errors.Join(ErrUnknown, e)
	}
	return nil
}
func Init(ctx context.Context, root *os.Root, s Scope) (View, error) {
	if e := s.Validate(); e != nil {
		return View{}, e
	}
	tree, e := winprivate.OpenMachineTree(root)
	if e != nil {
		return View{}, e
	}
	defer tree.Close()
	if e = verifyReservedScope(ctx, s); e != nil {
		return View{}, e
	}
	lock, e := tree.Lock(ctx, "execution.lock")
	if e != nil {
		return View{}, e
	}
	defer lock.Close()
	store := diskStore{tree, s}
	v, e := store.load()
	if e == nil {
		return visible(v), nil
	}
	if !errors.Is(e, os.ErrNotExist) {
		return View{}, e
	}
	names, e := tree.Names(2)
	if e != nil {
		return View{}, e
	}
	if len(names) != 1 || names[0] != "execution.lock" {
		return View{}, ErrConflict
	}
	if e = ctx.Err(); e != nil {
		return View{}, e
	}
	v = View{Scope: s, Records: []Record{}}
	raw, _ := json.Marshal(v)
	if e = tree.CreateAtomicFile(journalName, raw); e != nil {
		return View{}, errors.Join(ErrUnknown, e)
	}
	return v, nil
}
func visible(v View) View {
	for i := range v.Records {
		if v.Records[i].State == "running" {
			v.Records[i].State = "unknown"
		}
	}
	return v
}
func Inspect(ctx context.Context, root *os.Root, s Scope) (View, error) {
	tree, e := winprivate.OpenMachineTree(root)
	if e != nil {
		return View{}, e
	}
	defer tree.Close()
	lock, e := tree.Lock(ctx, "execution.lock")
	if e != nil {
		return View{}, e
	}
	defer lock.Close()
	v, e := (diskStore{tree, s}).load()
	return visible(v), e
}
func Execute(ctx context.Context, root *os.Root, s Scope, q Request, authorize func(context.Context) error) (Record, error) {
	if q.Validate(s) != nil || q.Files.Platform.Architecture != runtime.GOARCH || authorize == nil {
		return Record{}, ErrInvalid
	}
	ctx, cancel := context.WithDeadline(ctx, q.Files.Deadline)
	defer cancel()
	if e := ctx.Err(); e != nil {
		return Record{}, e
	}
	tree, e := winprivate.OpenMachineTree(root)
	if e != nil {
		return Record{}, e
	}
	defer tree.Close()
	lock, e := tree.Lock(ctx, "execution.lock")
	if e != nil {
		return Record{}, e
	}
	defer lock.Close()
	jobs, e := (diskStore{tree, s}).load()
	if e != nil {
		return Record{}, e
	}
	if q.Files.ExpectedRevision == int64(len(jobs.Records)) {
		p, loadErr := (preparationDisk{tree, s}).loadPreparation()
		if loadErr != nil && !errors.Is(loadErr, os.ErrNotExist) {
			return Record{}, loadErr
		}
		if loadErr == nil {
			if e = preparationAllowsExecution(p, q); e != nil {
				return Record{}, e
			}
		}
	}
	return apply(ctx, s, q, diskStore{tree, s}, nativeDriver{s}, authorize)
}

type nativeDriver struct{ scope Scope }

func (d nativeDriver) Verify(ctx context.Context, v Version) error {
	if e := verifyReservedScope(ctx, d.scope); e != nil {
		return e
	}
	root, e := os.OpenRoot(d.scope.PublicationRoot)
	if e != nil {
		return e
	}
	defer root.Close()
	files, e := projectpublish.VerifyWindows(ctx, root, v.Publication)
	if e != nil {
		return e
	}
	if d.scope.NativeExecutable != "" {
		if e = v.validate(d.scope); e != nil {
			return e
		}
		for _, entry := range files.Entries {
			if !entry.Directory && entry.Path == d.scope.NativeExecutable {
				return ctx.Err()
			}
		}
		return ErrConflict
	}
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
	binary, e := unit.ReadFile("nt-app-runner.exe", winprivate.MaxTreeFileBytes)
	if e != nil {
		return e
	}
	hash := sha256.Sum256(binary)
	if hex.EncodeToString(hash[:]) != d.scope.WrapperSHA256 {
		return ErrConflict
	}
	raw, e := unit.ReadFile("wrapper-"+v.Publication.Source.AttemptID+".json", projectwrapper.MaxConfigBytes)
	if e != nil {
		return e
	}
	defer clear(raw)
	config, e := projectwrapper.Decode(raw, v.ConfigSHA256)
	if e != nil {
		return e
	}
	if config.Publication != v.Publication || config.Binding != d.scope.Binding {
		return ErrConflict
	}
	definition, e := config.Definition(d.scope.WrapperExecutable, d.scope.configPath(v), d.scope.Account)
	if e != nil {
		return e
	}
	if !reflect.DeepEqual(definition.Spec, v.Spec) {
		return ErrConflict
	}
	return ctx.Err()
}
func (d nativeDriver) Inspect(ctx context.Context, v Version) error {
	_, e := projectscm.Inspect(ctx, v.Spec)
	return e
}
func (d nativeDriver) Install(ctx context.Context, old *Version, next Version) error {
	var r projectscm.Receipt
	var e error
	if old == nil {
		r, e = projectscm.Install(ctx, next.Spec)
	} else {
		r, e = projectscm.Replace(ctx, old.Spec, next.Spec)
	}
	if e != nil {
		return e
	}
	want, e := projectscm.Render(next.Spec)
	if e != nil || r != want.Receipt {
		return ErrConflict
	}
	return nil
}
func (d nativeDriver) Identity(ctx context.Context, v Version) error {
	sid, e := projectscm.ApplicationSID(ctx, v.Spec)
	if e != nil {
		return e
	}
	if sid != d.scope.Binding.ReaderSID {
		return ErrConflict
	}
	return nil
}
func (d nativeDriver) Start(ctx context.Context, v Version) error {
	_, e := projectscm.Start(ctx, v.Spec)
	return e
}
func (d nativeDriver) Stop(ctx context.Context, v Version) error {
	_, e := projectscm.Stop(ctx, v.Spec)
	return e
}
func (d nativeDriver) Health(ctx context.Context, v Version) error {
	before, e := projectscm.Inspect(ctx, v.Spec)
	if e != nil {
		return e
	}
	if before.State != "running" || before.ProcessID == 0 {
		return projectprocess.ErrHealth
	}
	health := projectprocess.WaitHealthy(ctx, v.Health)
	after, e := projectscm.Inspect(ctx, v.Spec)
	if e != nil {
		return e
	}
	if after.State != "running" || after.ProcessID != before.ProcessID {
		return projectprocess.ErrHealth
	}
	return health
}
