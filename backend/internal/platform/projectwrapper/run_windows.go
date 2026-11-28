//go:build windows

package projectwrapper

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"io"
	"os"
	"path"
	"path/filepath"
	"puppeteer/backend/internal/platform/winjob"
	"puppeteer/backend/internal/platform/winprivate"
	"strings"
	"time"
)

type pinnedApplication struct {
	process *winjob.Process
	files   []*os.File
	done    chan struct{}
	result  winjob.Result
}

func (p *pinnedApplication) Wait() winjob.Result { <-p.done; return p.result }
func (p *pinnedApplication) Stop() winjob.Result { p.process.Stop(); return p.Wait() }

// Run connects an already installed wrapper to SCM. It never installs a
// service, elevates the account, repairs ACLs, or accepts an arbitrary PID.
func Run(serviceName, configPath, configSHA string) error {
	if !strings.HasPrefix(serviceName, "nt-pdr-") || len(serviceName) > 120 || strings.ContainsAny(serviceName, `\/:`) {
		return ErrInvalid
	}
	// Register with SCM before SID lookup or token inspection. The service
	// dispatcher is the authority on whether SCM started this process.
	return svc.Run(serviceName, &service{prepare: func(ctx context.Context) (application, error) {
		return prepareOwnedApplication(ctx, serviceName, configPath, configSHA)
	}})
}

func prepareOwnedApplication(ctx context.Context, serviceName, configPath, configSHA string) (application, error) {
	sid, domain, _, e := windows.LookupSID("", `NT SERVICE\`+serviceName)
	if e != nil {
		return nil, startupError{exitSID, e}
	}
	if !strings.EqualFold(domain, "NT SERVICE") {
		return nil, startupError{exitSID, ErrInvalid}
	}
	reader := sid.String()
	if e = winprivate.RequireApplicationIdentity(reader); e != nil {
		return nil, startupError{exitIdentity, e}
	}
	return prepareApplication(ctx, serviceName, configPath, configSHA, reader)
}

func prepareApplication(ctx context.Context, serviceName, configPath, configSHA, reader string) (application, error) {
	configFile, e := winprivate.OpenApplicationFile(configPath, reader)
	if e != nil {
		return nil, startupError{exitConfigRead, e}
	}
	pins := []*os.File{configFile}
	handedOff := false
	defer func() {
		if !handedOff {
			for _, file := range pins {
				file.Close()
			}
		}
	}()
	raw, e := io.ReadAll(io.LimitReader(configFile, MaxConfigBytes+1))
	if e != nil {
		return nil, e
	}
	config, e := Decode(raw, configSHA)
	clear(raw)
	if e != nil {
		return nil, e
	}
	if config.ServiceName() != serviceName || config.Binding.ReaderSID != reader || filepath.Base(configPath) != "wrapper-"+config.Publication.Source.AttemptID+".json" {
		return nil, ErrIntegrity
	}
	unitPath := filepath.Dir(configPath)
	versionPath := filepath.Join(unitPath, config.Publication.Directory())
	if filepath.Base(unitPath) != config.Binding.Directory() {
		return nil, ErrIntegrity
	}
	for _, name := range []string{filepath.Dir(versionPath), versionPath} {
		file, e := winprivate.OpenApplicationDirectory(name, reader)
		if e != nil {
			return nil, e
		}
		pins = append(pins, file)
	}
	payload := filepath.Join(versionPath, "payload")
	directories := map[string]bool{".": true}
	for _, entry := range config.Files.Entries {
		if entry.Directory {
			directories[entry.Path] = true
		}
		for p := path.Dir(entry.Path); p != "."; p = path.Dir(p) {
			directories[p] = true
		}
	}
	for name := range directories {
		if e = ctx.Err(); e != nil {
			return nil, e
		}
		file, e := winprivate.OpenApplicationDirectory(filepath.Join(payload, filepath.FromSlash(name)), reader)
		if e != nil {
			return nil, e
		}
		pins = append(pins, file)
	}
	for _, entry := range config.Files.Entries {
		if entry.Directory {
			continue
		}
		if e = ctx.Err(); e != nil {
			return nil, e
		}
		file, e := winprivate.OpenApplicationFile(filepath.Join(payload, filepath.FromSlash(entry.Path)), reader)
		if e != nil {
			return nil, e
		}
		pins = append(pins, file)
		hash := sha256.New()
		n, e := io.Copy(hash, io.LimitReader(wrapperReader{ctx, file}, entry.Size+1))
		if e != nil {
			return nil, e
		}
		if n != entry.Size || hex.EncodeToString(hash.Sum(nil)) != entry.SHA256 {
			return nil, ErrIntegrity
		}
	}
	environment := append([]string{}, config.Environment...)
	windir, e := windows.GetWindowsDirectory()
	if e != nil {
		return nil, e
	}
	hasRoot := false
	for _, value := range environment {
		key, value, _ := strings.Cut(value, "=")
		if strings.EqualFold(key, "SystemRoot") {
			if !strings.EqualFold(value, windir) {
				return nil, ErrInvalid
			}
			hasRoot = true
		}
	}
	if !hasRoot {
		environment = append(environment, "SystemRoot="+windir)
	}
	output := newOutputBuffer(config)
	if e = serveOutput(ctx, reader, configSHA, output); e != nil {
		return nil, e
	}
	process, e := winjob.StartApplication(ctx, winjob.Spec{Executable: filepath.Join(payload, filepath.FromSlash(config.Executable)), Directory: filepath.Join(payload, filepath.FromSlash(config.WorkingDirectory)), Arguments: config.Arguments, Environment: environment, MaxProcesses: config.MaxProcesses}, reader, output)
	if e != nil {
		return nil, startupError{exitCreateProcess, e}
	}
	owned := &pinnedApplication{process: process, files: pins, done: make(chan struct{})}
	handedOff = true
	go func() {
		result := process.Wait()
		for _, file := range pins {
			result.Err = errors.Join(result.Err, file.Close())
		}
		owned.result = result
		close(owned.done)
	}()
	// Running means the owned process has survived startup, not HTTP health.
	timer := time.NewTimer(250 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return owned, ctx.Err()
	case <-owned.done:
		return owned, ErrIntegrity
	case <-timer.C:
		return owned, nil
	}
}

type wrapperReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r wrapperReader) Read(p []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	return r.reader.Read(p)
}
