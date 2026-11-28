//go:build windows

package main

import (
	"os"
	"puppeteer/backend/internal/platform/winprivate"
)

func createBindingState(path string, data []byte) error { return winprivate.Create(path, data) }
func readBindingState(path string) ([]byte, error)      { return winprivate.Read(path) }

func createResultFile(root *os.Root, name string) (*os.File, error) {
	tree, err := winprivate.OpenUserTree(root)
	if err != nil {
		return nil, err
	}
	defer tree.Close()
	return tree.NewLocalResultFile(name)
}
func createTaskDirectory(path string) error { return winprivate.CreateDirectory(path) }
