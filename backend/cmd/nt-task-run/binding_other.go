//go:build !windows && !linux

package main

import (
	"os"
	"puppeteer/backend/internal/platform/projectprocess"
)

func createBindingState(string, []byte) error { return projectprocess.ErrUnsupported }
func readBindingState(string) ([]byte, error) { return nil, projectprocess.ErrUnsupported }

func createResultFile(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
}
func createTaskDirectory(path string) error { return os.Mkdir(path, 0700) }
