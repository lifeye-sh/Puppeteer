//go:build windows

package agent

import (
	"context"
	"errors"
	"puppeteer/backend/internal/platform/winprivate"
	"testing"
)

func TestWindowsProvisioningProductionIdentityGate(t *testing.T) {
	if winprivate.RequireLocalSystem() == nil {
		return
	}
	c, _ := windowsPreparationFixture(t)
	if err := provisionWindowsUnit(context.Background(), c.WindowsServiceUnits[0], provisioningPE()); !errors.Is(err, winprivate.ErrServiceIdentity) {
		t.Fatal("production gate", err)
	}
}
