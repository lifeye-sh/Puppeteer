//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"puppeteer/backend/internal/agent"
	"puppeteer/backend/internal/platform/projectwrapper"
	"puppeteer/backend/internal/platform/winprivate"
)

func provisionWindowsFromFiles(ctx context.Context, configPath, wrapperPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := winprivate.RequireLocalSystem(); err != nil {
		return err
	}
	if !windowsProvisionPath(configPath) || wrapperPath != "" && !windowsProvisionPath(wrapperPath) {
		return errors.New("Windows provisioning requires absolute local file paths")
	}
	raw, err := (winprivate.MachineStore{}).Read(configPath)
	if err != nil {
		return errors.New("private service configuration unavailable")
	}
	defer clear(raw)
	// Reuse all service identity, deployment and transport validation. The
	// returned worker is deliberately never started by this local command.
	if _, err = prepareWindowsConfig(ctx, configPath, raw); err != nil {
		return err
	}
	var config agent.Config
	if err = json.Unmarshal(raw, &config); err != nil {
		return errors.New("invalid service configuration")
	}
	if len(config.FileUnits) > 0 {
		if err = agent.ProvisionIISUnits(ctx, config); err != nil {
			return err
		}
		if len(config.WindowsServiceUnits) == 0 && wrapperPath == "" {
			return nil
		}
	}
	if wrapperPath == "" {
		return agent.ProvisionWindowsServiceUnits(ctx, config, nil)
	}
	file, err := os.Open(wrapperPath)
	if err != nil {
		return errors.New("local wrapper distribution unavailable")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > projectwrapper.MaxExecutableBytes {
		return errors.New("invalid local wrapper distribution")
	}
	wrapper, err := io.ReadAll(io.LimitReader(file, projectwrapper.MaxExecutableBytes+1))
	if err != nil {
		return errors.New("cannot read local wrapper distribution")
	}
	return agent.ProvisionWindowsServiceUnits(ctx, config, wrapper)
}

func windowsProvisionPath(path string) bool {
	volume := filepath.VolumeName(path)
	return len(volume) == 2 && volume[1] == ':' && ((volume[0] >= 'A' && volume[0] <= 'Z') || (volume[0] >= 'a' && volume[0] <= 'z')) && filepath.IsAbs(path) && filepath.Clean(path) == path
}
