//go:build !windows

package main

import (
	"context"
	"errors"
)

func windowsServiceCommand(context.Context, string, string, string) error {
	return errors.New("Windows service management requires Windows")
}

func windowsServiceEnroll(context.Context, string, string, string, string, string) error {
	return errors.New("Windows service enrollment requires Windows")
}
