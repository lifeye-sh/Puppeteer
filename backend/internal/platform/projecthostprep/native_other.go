//go:build !windows && !linux

package projecthostprep

import "context"

func InitDirectory(string) error                         { return ErrSource }
func verifyPackage(context.Context, Local, string) error { return ErrSource }

func openJournal(string) (journal, error)                    { return nil, ErrSource }
func bootID(context.Context) (string, error)                 { return "", ErrSource }
func inspect(context.Context, Local) (string, error)         { return "", ErrSource }
func install(context.Context, Local, string) (string, error) { return "", ErrSource }
