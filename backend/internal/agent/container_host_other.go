//go:build !windows

package agent

import "puppeteer/backend/internal/platform/wincontainer"

func containerHost() (wincontainer.Host, error) { return wincontainer.Host{}, wincontainer.ErrInvalid }
func lockContainerUnit(string) (func(), error)  { return nil, wincontainer.ErrInvalid }
