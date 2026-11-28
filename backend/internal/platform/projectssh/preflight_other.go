//go:build !linux

package projectssh

import "context"

func collect(context.Context, Request) (Evidence, error) { return Evidence{}, ErrInvalid }
