//go:build !windows

package main

import (
	"context"
	"errors"
)

func provisionWindowsFromFiles(context.Context, string, string) error {
	return errors.New("Windows unit provisioning requires Windows LocalSystem")
}
