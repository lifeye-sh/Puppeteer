//go:build !linux && !windows

package main

import (
	"os"

	"puppeteer/backend/internal/platform/projectprocess"
)

func openDefinition(string) (*os.File, error)                  { return nil, projectprocess.ErrUnsupported }
func lockWorkingDirectory(*os.File, string) error              { return projectprocess.ErrUnsupported }
func publishWithoutReplacement(*os.File, string, string) error { return projectprocess.ErrUnsupported }

func acquireWorkingDirectory(*os.Root, *os.File, string) (func(), error) {
	return nil, projectprocess.ErrUnsupported
}
func syncArchiveDirectory(*os.File) error { return projectprocess.ErrUnsupported }
