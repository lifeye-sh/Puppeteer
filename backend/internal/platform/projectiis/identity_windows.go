//go:build windows

package projectiis

import (
	"context"
	"golang.org/x/sys/windows"
	"puppeteer/backend/internal/platform/winprivate"
	"strings"
)

// ApplicationSID is read-only. It verifies the owned site/pool before and after
// resolving the virtual account; authentication settings are never changed.
func ApplicationSID(ctx context.Context, s Spec) (string, error) {
	d, e := Render(s)
	if e != nil {
		return "", e
	}
	if _, e = Inspect(ctx, s); e != nil {
		return "", e
	}
	sid, domain, _, e := windows.LookupSID("", `IIS APPPOOL\`+d.PoolName)
	if e != nil {
		return "", e
	}
	if !strings.EqualFold(domain, "IIS APPPOOL") || !winprivate.ValidApplicationSID(sid.String()) || !strings.HasPrefix(sid.String(), "S-1-5-82-") {
		return "", ErrConflict
	}
	if _, e = Inspect(ctx, s); e != nil {
		return "", e
	}
	return sid.String(), nil
}
