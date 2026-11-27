//go:build windows

package main

import "puppeteer/backend/internal/platform/winprivate"

func readPrivate(path string) ([]byte, error)     { return winprivate.Read(path) }
func createPrivate(path string, raw []byte) error { return winprivate.Create(path, raw) }
