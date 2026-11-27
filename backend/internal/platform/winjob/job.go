// Package winjob owns a newly created nonprivileged Windows process tree.
// It is a service-wrapper primitive, not remote execution authorization or a
// sandbox. Callers must verify executable/runtime ownership before starting.
package winjob

import "errors"

var ErrInvalid = errors.New("invalid Windows process configuration")
var ErrPrivilege = errors.New("application process cannot run with Agent machine privileges")
var ErrCleanup = errors.New("Windows process tree termination could not be confirmed")

type Spec struct {
	Executable   string
	Directory    string
	Arguments    []string
	Environment  []string
	MaxProcesses uint32
}
type Result struct {
	ExitCode  uint32
	Cancelled bool
	Err       error
}
