package projectrunner

import (
	"context"
	"os"
	"runtime"
)

func LocalPlatform() Platform { return Platform{OS: runtime.GOOS, Architecture: runtime.GOARCH} }

// CollectHost reads fixed local facts only. It never resolves an address, invokes
// an executable, installs software, changes services or reads arbitrary paths.
func CollectHost(ctx context.Context) (ProbeEvidence, error) {
	if err := ctx.Err(); err != nil {
		return ProbeEvidence{}, err
	}
	if !LocalPlatform().valid() {
		return ProbeEvidence{}, ErrUnsupported
	}
	e, err := collectHost()
	if err != nil {
		return ProbeEvidence{}, err
	}
	if err = ctx.Err(); err != nil {
		return ProbeEvidence{}, err
	}
	return e, nil
}
func directoryPresent(path string) (bool, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.IsDir(), nil
}
