package agent

import (
	"github.com/google/uuid"
	"path/filepath"
	"puppeteer/backend/internal/platform/projectrunner"
	"runtime"
	"testing"
)

func TestFileUnitExplicitOptIn(t *testing.T) {
	c, q := localProbeFixture()
	request := projectrunner.FileRequest{Binding: q.Binding, UnitID: uuid.NewString()}
	if _, _, err := c.fileUnit(request); err == nil {
		t.Fatal("probe enabled writes")
	}
	c.FileUnits = []FileUnit{{ProjectID: q.Binding.ProjectID, UnitID: request.UnitID, Root: filepath.Join(t.TempDir(), "unit")}}
	if runtime.GOOS != "linux" {
		if c.validateFileUnits() == nil {
			t.Fatal("unsupported platform accepted")
		}
		return
	}
	if _, _, err := c.fileUnit(request); err != nil {
		t.Fatal(err)
	}
	bad := request
	bad.UnitID = uuid.NewString()
	if _, _, err := c.fileUnit(bad); err == nil {
		t.Fatal("unlisted unit accepted")
	}
	bad = request
	bad.Binding.ProjectID = uuid.NewString()
	if _, _, err := c.fileUnit(bad); err == nil {
		t.Fatal("cross project accepted")
	}
	other := c.FileUnits[0]
	other.UnitID = uuid.NewString()
	other.Root = filepath.Join(other.Root, "nested")
	c.FileUnits = append(c.FileUnits, other)
	if c.validateFileUnits() == nil {
		t.Fatal("nested roots accepted")
	}
	attempts := &probeAttempts{}
	if !attempts.claimFile() || !attempts.claimFile() || attempts.claimFile() {
		t.Fatal("file allocation bound")
	}
	attempts.releaseFile()
	if !attempts.claimFile() {
		t.Fatal("file allocation leaked")
	}
}
