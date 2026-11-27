package projecthostprep

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/winprivate"
)

// A LocalSystem operator may exercise this on a machine with an already
// enabled IIS role. The test checks that condition before invoking Execute.
func TestWindowsExistingIISHostPreparation(t *testing.T) {
	if os.Getenv("NT_PDR_HOST_PREP_WINDOWS") != "1" {
		t.Skip("LocalSystem IIS acceptance required")
	}
	scope := Scope{ProjectID: uuid.NewString(), UnitID: uuid.NewString(), Kind: "windows-feature", Package: "IIS-WebServerRole"}
	local := Local{Scope: scope, Directory: filepath.Join(os.Getenv("ProgramData"), "nt-pdr-hostprep-"+uuid.NewString())}
	if e := winprivate.RequireLocalSystem(); e != nil {
		t.Fatal(e)
	}
	state, e := inspect(t.Context(), local)
	if e != nil || state != "ready" {
		t.Fatalf("this check needs an existing enabled IIS role: %s %v", state, e)
	}
	if e = (winprivate.MachineStore{}).CreateDirectory(local.Directory); e != nil {
		t.Fatal(e)
	}
	now := time.Now().UTC()
	m := Message{Type: Stream, Operation: "apply", Scope: scope, AgentID: uuid.NewString(), AssetID: uuid.NewString(), RequestID: uuid.NewString(), QueryID: uuid.NewString(), PlanSHA: strings.Repeat("a", 64), Epoch: 1, IssuedAt: now, Deadline: now.Add(4 * time.Minute)}
	t.Cleanup(func() {
		p := filepath.Join(local.Directory, m.RequestID+".json")
		if e := os.Remove(p); e != nil && !os.IsNotExist(e) {
			t.Error(e)
		}
		if e := os.Remove(local.Directory); e != nil {
			t.Error(e)
		}
	})
	for _, op := range []string{"apply", "apply", "check"} {
		m.Operation = op
		m.QueryID = uuid.NewString()
		result, e := Execute(t.Context(), local, m, "windows")
		if e != nil || result.State != "ready" {
			t.Fatal(op, result, e)
		}
		t.Log(op, result.State)
	}
}

// Verify genuine installer media without installing the product or opening a
// host-preparation journal. The caller provides the independently pinned values.
func TestWindowsPinnedRuntimeMedia(t *testing.T) {
	path := os.Getenv("NT_PDR_READONLY_MSI")
	if path == "" {
		t.Skip("authorized read-only vendor media required")
	}
	local := Local{Scope: Scope{ProjectID: uuid.NewString(), UnitID: uuid.NewString(), Kind: "windows-runtime-msi", Package: "nodejs", ProductCode: os.Getenv("NT_PDR_MSI_PRODUCTCODE"), Version: os.Getenv("NT_PDR_MSI_VERSION"), SHA256: os.Getenv("NT_PDR_MSI_DIGEST")}}
	if !local.Scope.Valid("windows") {
		t.Fatal("invalid expected installer identity")
	}
	if err := verifySource(t.Context(), path, local.Scope.SHA256); err != nil {
		t.Fatal(err)
	}
	if err := verifyPackage(t.Context(), local, path); err != nil {
		t.Fatal(err)
	}
	local.Scope.ProductCode = "{00000000-0000-0000-0000-000000000001}"
	if err := verifyPackage(t.Context(), local, path); err == nil {
		t.Fatal("wrong product accepted")
	}
}
