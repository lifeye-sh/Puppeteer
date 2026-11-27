//go:build !linux && !windows

package projectrunner

func collectHost() (ProbeEvidence, error) { return ProbeEvidence{}, ErrUnsupported }
