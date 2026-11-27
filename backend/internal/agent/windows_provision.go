package agent

import (
	"bytes"
	"context"
	"errors"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectwrapper"
)

// ProvisionWindowsServiceUnits is a local operator port, never a network
// operation. Private/public base directories must already have their required
// ACLs. The wrapper distribution hash comes from local configuration.
func ProvisionWindowsServiceUnits(ctx context.Context, c Config, wrapper []byte) error {
	return provisionWindowsServiceUnits(ctx, c, wrapper, projectrunner.LocalPlatform(), provisionWindowsUnit)
}
func provisionWindowsServiceUnits(ctx context.Context, c Config, wrapper []byte, platform projectrunner.Platform, provision func(context.Context, WindowsServiceUnit, []byte) error) error {
	if err := c.validateWindowsServiceUnitsFor(platform.OS); err != nil {
		return err
	}
	if len(c.WindowsServiceUnits) == 0 || provision == nil {
		return errors.New("no Windows deployment units configured")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(wrapper) > projectwrapper.MaxExecutableBytes {
		return errors.New("invalid local wrapper distribution")
	}
	units := append([]WindowsServiceUnit{}, c.WindowsServiceUnits...)
	wrapper = bytes.Clone(wrapper)
	// Validate every unit before changing the first one. Different pinned
	// distributions require separate local provisioning invocations.
	checked := map[string]bool{}
	for _, u := range units {
		if u.Scope.NativeExecutable != "" {
			continue
		}
		if !checked[u.Scope.WrapperSHA256] {
			if err := projectwrapper.ValidateExecutable(wrapper, u.Scope.WrapperSHA256, platform.Architecture); err != nil {
				return err
			}
			checked[u.Scope.WrapperSHA256] = true
		}
	}
	for _, u := range units {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := provision(ctx, u, wrapper); err != nil {
			return err
		}
	}
	return ctx.Err()
}
