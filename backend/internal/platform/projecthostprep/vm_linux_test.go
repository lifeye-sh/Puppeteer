package projecthostprep

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// These two halves run on the same disposable VM, separated by a real
// operator-initiated reboot. They never install packages or reboot the guest.
func TestDebianHostPreparationAcrossBoot(t *testing.T) {
	phase := os.Getenv("NT_PDR_PREP_BOOT_PHASE")
	if phase == "" {
		t.Skip("disposable Debian VM with operator reboot required")
	}
	if _, e := os.Stat("/etc/nt-pdr-disposable-vm"); e != nil || os.Geteuid() != 0 {
		t.Fatal("VM marker and root required")
	}
	virt, e := exec.Command("/usr/bin/systemd-detect-virt", "--vm").Output()
	if e != nil || strings.TrimSpace(string(virt)) != "microsoft" {
		t.Fatal("requires disposable Hyper-V guest")
	}
	const dir = "/var/lib/nt-pdr-hostprep-boot-acceptance"
	const marker = "/run/reboot-required"
	boot, e := bootID(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	type fixture struct {
		Message     Message
		InitialBoot string
	}
	var f fixture
	if phase == "before" {
		out, e := exec.Command("/usr/bin/dpkg-query", "-W", "-f=${db:Status-Status}\t${Version}", "python3").Output()
		if e != nil || !strings.HasPrefix(string(out), "installed\t") {
			t.Fatal("existing Debian python3 required")
		}
		version := strings.TrimPrefix(string(out), "installed\t")
		// This checks a pre-existing shared runtime and never enters the package
		// installation path. Require the actual distribution source checksum.
		archive, e := exec.Command("/usr/bin/apt-cache", "show", "python3="+version).Output()
		if e != nil {
			t.Fatal("matching Debian package metadata required")
		}
		var sha string
		for _, line := range strings.Split(string(archive), "\n") {
			if strings.HasPrefix(line, "SHA256: ") {
				sha = strings.TrimSpace(strings.TrimPrefix(line, "SHA256: "))
				break
			}
		}
		if !digestPattern.MatchString(sha) {
			t.Fatal("Debian source checksum required")
		}
		scope := Scope{ProjectID: uuid.NewString(), UnitID: uuid.NewString(), Kind: "debian-runtime", Package: "python3", Version: version, SHA256: sha}
		local := Local{Directory: dir, Scope: scope}
		if st, e := inspect(t.Context(), local); e != nil || st != "ready" {
			t.Fatal("require ready package and no prior host restart marker", st, e)
		}
		if e = InitDirectory(dir); e != nil {
			t.Fatal(e)
		}
		f.InitialBoot = boot
		f.Message = Message{Type: Stream, Operation: "apply", Scope: scope, AgentID: uuid.NewString(), AssetID: uuid.NewString(), RequestID: uuid.NewString(), QueryID: uuid.NewString(), PlanSHA: scope.Digest(), Epoch: 1, IssuedAt: time.Now().UTC(), Deadline: time.Now().UTC().Add(time.Minute)}
		b, _ := json.Marshal(f)
		if e = os.WriteFile(filepath.Join(dir, "fixture.json"), b, 0600); e != nil {
			t.Fatal(e)
		}
		flag, e := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if e != nil {
			t.Fatal(e)
		}
		_, e = flag.WriteString("Next Terminal disposable boot acceptance\n")
		if e != nil {
			t.Fatal(e)
		}
		flag.Close()
		for _, op := range []string{"apply", "check"} {
			f.Message.Operation = op
			f.Message.QueryID = uuid.NewString()
			r, e := Execute(t.Context(), local, f.Message, "linux")
			if e != nil || r.State != "waiting_restart" {
				t.Fatal(op, r, e)
			}
			t.Logf("%s %s boot=%s package=%s source=%s", op, r.State, boot, version, sha)
		}
		return
	}
	if phase != "after" {
		t.Fatal("unknown test phase")
	}
	raw, e := os.ReadFile(filepath.Join(dir, "fixture.json"))
	if e != nil || json.Unmarshal(raw, &f) != nil || !validID(f.Message.RequestID) || f.InitialBoot == boot {
		t.Fatal("require prior receipt and new guest boot")
	}
	f.Message.Operation = "check"
	f.Message.Epoch++
	f.Message.QueryID = uuid.NewString()
	f.Message.IssuedAt = time.Now().UTC()
	f.Message.Deadline = f.Message.IssuedAt.Add(time.Minute)
	r, e := Execute(context.Background(), Local{Directory: dir, Scope: f.Message.Scope}, f.Message, "linux")
	if e != nil || r.State != "ready" {
		t.Fatal(r, e)
	}
	t.Logf("read-only recheck %s boot=%s previous=%s", r.State, boot, f.InitialBoot)
	for _, n := range []string{f.Message.RequestID + ".json", f.Message.RequestID + ".restart", "fixture.json"} {
		if e = os.Remove(filepath.Join(dir, n)); e != nil {
			t.Fatal(e)
		}
	}
	if e = os.Remove(dir); e != nil {
		t.Fatal(e)
	}
}
