//go:build linux

package projectpublish

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"puppeteer/backend/internal/platform/projectfiles"
)

var fixtureBinding = Binding{Owner: projectfiles.ReleaseOwner{ProjectID: "12345678-1234-1234-1234-123456789abc", UnitID: "22345678-1234-1234-1234-123456789abc"}, UID: 65534, GID: 65534}

func fixture(t *testing.T) (*os.Root, *os.Root, projectfiles.Receipt) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("root publication boundary requires disposable root container")
	}
	base, err := os.MkdirTemp("", "pdr-publish-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	if err = os.Chmod(base, 0755); err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]os.FileMode{"private": 0700, "public": 0755} {
		if err = os.Mkdir(filepath.Join(base, name), mode); err != nil {
			t.Fatal(err)
		}
		if err = os.Chmod(filepath.Join(base, name), mode); err != nil {
			t.Fatal(err)
		}
	}
	source, err := os.OpenRoot(filepath.Join(base, "private"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { source.Close() })
	parent, err := os.OpenRoot(filepath.Join(base, "public"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { parent.Close() })
	var data bytes.Buffer
	zw := zip.NewWriter(&data)
	for _, name := range []string{"www/index.html", "bin/app", "空目录/"} {
		h := &zip.FileHeader{Name: name, Method: zip.Store}
		h.SetMode(0600)
		if name == "bin/app" {
			h.SetMode(0700)
		}
		w, e := zw.CreateHeader(h)
		if e != nil {
			t.Fatal(e)
		}
		if name != "空目录/" {
			w.Write([]byte("v1"))
		}
	}
	if err = zw.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := projectfiles.Stage(context.Background(), source, projectfiles.Input{AttemptID: "33333333-1234-1234-1234-123456789abc", ArtifactSHA256: digest(data.Bytes())}, data.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return source, parent, r
}
func prepare(t *testing.T, parent *os.Root) *os.Root {
	t.Helper()
	root, err := Provision(context.Background(), parent, fixtureBinding)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}

func TestPublicationIdentityHelper(t *testing.T) {
	if os.Getenv("PDR_PUBLICATION_HELPER") != "1" {
		t.Skip("credential-switch child")
	}
	if _, err := Provision(context.Background(), nil, fixtureBinding); !errors.Is(err, ErrDenied) {
		os.Exit(38)
	}
	payload := os.Getenv("PDR_PAYLOAD")
	file := filepath.Join(payload, "www/index.html")
	data, err := os.ReadFile(file)
	if os.Getenv("PDR_DENIED") == "1" {
		if !errors.Is(err, os.ErrPermission) {
			os.Exit(30)
		}
		return
	}
	if err != nil || string(data) != "v1" {
		os.Exit(31)
	}
	if err = os.WriteFile(file, []byte("xx"), 0600); !errors.Is(err, os.ErrPermission) {
		os.Exit(32)
	}
	if err = os.Chmod(file, 0600); !errors.Is(err, os.ErrPermission) {
		os.Exit(33)
	}
	if err = os.Remove(file); !errors.Is(err, os.ErrPermission) {
		os.Exit(34)
	}
	if err = os.Symlink("/etc/passwd", filepath.Join(payload, "escape")); !errors.Is(err, os.ErrPermission) {
		os.Exit(35)
	}
	if _, err = os.ReadFile(os.Getenv("PDR_PRIVATE")); !errors.Is(err, os.ErrPermission) {
		os.Exit(36)
	}
	if _, err = os.ReadFile(filepath.Join(filepath.Dir(payload), manifestFile)); !errors.Is(err, os.ErrPermission) {
		os.Exit(37)
	}
}
func asIdentity(t *testing.T, payload, private string, uid, gid uint32, denied bool) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// go test's build directory can be private to root. The fixture helper
	// needs a traversable, disposable path to exercise another real UID.
	helper := filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(payload))), "credential-helper")
	raw, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(helper, raw, 0755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(helper, "-test.run=^TestPublicationIdentityHelper$")
	cmd.Env = []string{"PDR_PUBLICATION_HELPER=1", "PDR_PAYLOAD=" + payload, "PDR_PRIVATE=" + private, "PDR_DENIED=" + strconv.Itoa(map[bool]int{true: 1, false: 0}[denied])}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uid, Gid: gid, Groups: []uint32{gid}}}
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatal("credential-bound filesystem checks", string(raw), err)
	}
}
func TestPublicationCopiesAndEnforcesServicePermissions(t *testing.T) {
	source, parent, receipt := fixture(t)
	root := prepare(t, parent)
	ctx := context.Background()
	r, err := Publish(ctx, source, root, fixtureBinding, receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err = Verify(ctx, root, r); err != nil {
		t.Fatal(err)
	}
	if err = Confirm(ctx, root, r); err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(source.Name(), receipt.Candidate(), "payload/www/index.html")
	asIdentity(t, filepath.Join(root.Name(), r.Payload()), private, 65534, 65534, false)
	asIdentity(t, filepath.Join(root.Name(), r.Payload()), private, 65533, 65533, true)
	a, _ := os.Stat(private)
	b, _ := root.Stat(r.Payload() + "/www/index.html")
	if a.Sys().(*syscall.Stat_t).Ino == b.Sys().(*syscall.Stat_t).Ino && a.Sys().(*syscall.Stat_t).Dev == b.Sys().(*syscall.Stat_t).Dev {
		t.Fatal("hard-linked private payload")
	}
	if _, err = projectfiles.Verify(ctx, source, receipt); err != nil {
		t.Fatal("private source changed", err)
	}
	if _, err = Publish(ctx, source, root, fixtureBinding, receipt); !errors.Is(err, ErrConflict) {
		t.Fatal("duplicate version overwritten", err)
	}
	other := fixtureBinding
	other.Owner.ProjectID = "44444444-1234-1234-1234-123456789abc"
	if _, err = Provision(ctx, parent, other); !errors.Is(err, ErrConflict) {
		t.Fatal("root rebound to another project", err)
	}
	other = fixtureBinding
	other.UID = 65533
	if _, err = Provision(ctx, parent, other); !errors.Is(err, ErrConflict) {
		t.Fatal("identity changed", err)
	}
}
func TestPublicationInterruptionAndConcurrency(t *testing.T) {
	for _, point := range []string{"sealed", "renamed"} {
		t.Run(point, func(t *testing.T) {
			source, parent, receipt := fixture(t)
			root := prepare(t, parent)
			ctx := context.Background()
			r, err := publish(ctx, source, root, fixtureBinding, receipt, func(at string) error {
				if at == point {
					return context.Canceled
				}
				return nil
			})
			if point == "sealed" {
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				if _, e := root.Stat(r.Directory()); !errors.Is(e, os.ErrNotExist) {
					t.Fatal("incomplete version became public", e)
				}
				if _, err = Publish(ctx, source, root, fixtureBinding, receipt); err != nil {
					t.Fatal("ordinary failed copy was not cleaned", err)
				}
			} else {
				if !errors.Is(err, ErrUncertain) {
					t.Fatal(err)
				}
				if err = Confirm(ctx, root, r); err != nil {
					t.Fatal("retained version did not reconcile", err)
				}
			}
		})
	}
	source, parent, receipt := fixture(t)
	root := prepare(t, parent)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := Publish(context.Background(), source, root, fixtureBinding, receipt)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	success, conflict := 0, 0
	for err := range results {
		if err == nil {
			success++
		} else if errors.Is(err, ErrConflict) {
			conflict++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatal(success, conflict)
	}
}
func TestPublicationTamperingAndReservedPending(t *testing.T) {
	for _, kind := range []string{"content", "permissions", "extra", "symlink", "hardlink", "metadata"} {
		t.Run(kind, func(t *testing.T) {
			source, parent, receipt := fixture(t)
			root := prepare(t, parent)
			ctx := context.Background()
			r, err := Publish(ctx, source, root, fixtureBinding, receipt)
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(root.Name(), r.Payload(), "www/index.html")
			switch kind {
			case "content":
				err = os.WriteFile(file, []byte("xx"), 0440)
			case "permissions":
				err = os.Chmod(file, 0640)
			case "extra":
				err = root.WriteFile(r.Payload()+"/extra", []byte("x"), 0600)
			case "symlink":
				err = os.Remove(file)
				if err == nil {
					err = os.Symlink("/etc/passwd", file)
				}
			case "hardlink":
				err = os.Link(file, filepath.Join(root.Name(), "additional-link"))
			case "metadata":
				err = root.WriteFile(r.Directory()+"/"+manifestFile, []byte("{}"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err = Verify(ctx, root, r); err == nil {
				t.Fatal("tampering accepted")
			}
			if err = Confirm(ctx, root, r); err == nil {
				t.Fatal("tampering reconciled")
			}
		})
	}
	source, parent, receipt := fixture(t)
	root := prepare(t, parent)
	reserved := pendingDirectory + "/" + receipt.AttemptID
	if err := root.Mkdir(reserved, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := Publish(context.Background(), source, root, fixtureBinding, receipt); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if _, err := root.Stat(reserved); err != nil {
		t.Fatal("pre-existing pending was erased", err)
	}
}
func aclBytes() []byte {
	raw := make([]byte, 4+5*8)
	binary.LittleEndian.PutUint32(raw, 2)
	for i, e := range [][3]uint32{{1, 7, ^uint32(0)}, {2, 5, 65533}, {4, 5, ^uint32(0)}, {16, 5, ^uint32(0)}, {32, 5, ^uint32(0)}} {
		p := raw[4+i*8:]
		binary.LittleEndian.PutUint16(p, uint16(e[0]))
		binary.LittleEndian.PutUint16(p[2:], uint16(e[1]))
		binary.LittleEndian.PutUint32(p[4:], e[2])
	}
	return raw
}
func TestPublicationRejectsInheritedACL(t *testing.T) {
	for _, kind := range []string{"system.posix_acl_access", "system.posix_acl_default"} {
		t.Run(kind, func(t *testing.T) {
			_, parent, _ := fixture(t)
			f, err := parent.Open(".")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err = unix.Fsetxattr(int(f.Fd()), kind, aclBytes(), 0); err != nil {
				t.Fatal("fixture requires POSIX ACL support", err)
			}
			if _, err = Provision(context.Background(), parent, fixtureBinding); err == nil {
				t.Fatal("extended ACL parent accepted")
			}
		})
	}
}

func TestPublicationCrashHelper(t *testing.T) {
	if os.Getenv("PDR_PUBLICATION_CRASH") != "1" {
		t.Skip("process interruption helper")
	}
	source, err := os.OpenRoot(os.Getenv("PDR_SOURCE"))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	destination, err := os.OpenRoot(os.Getenv("PDR_DESTINATION"))
	if err != nil {
		t.Fatal(err)
	}
	defer destination.Close()
	var sourceReceipt projectfiles.Receipt
	if err = json.Unmarshal([]byte(os.Getenv("PDR_SOURCE_RECEIPT")), &sourceReceipt); err != nil {
		t.Fatal(err)
	}
	files, err := projectfiles.Verify(context.Background(), source, sourceReceipt)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(manifest{Version: 1, Binding: fixtureBinding, Source: sourceReceipt, Files: files})
	receipt := Receipt{Binding: fixtureBinding, Source: sourceReceipt, ManifestSHA256: digest(raw)}
	encoded, _ := json.Marshal(receipt)
	_, err = publish(context.Background(), source, destination, fixtureBinding, sourceReceipt, func(at string) error {
		if at == os.Getenv("PDR_POINT") {
			if err := os.WriteFile(os.Getenv("PDR_CHECKPOINT"), encoded, 0600); err != nil {
				return err
			}
			time.Sleep(time.Hour) // Parent SIGKILL bypasses all deferred cleanup.
		}
		return nil
	})
	t.Fatal("helper unexpectedly returned", err)
}

func TestPublicationSurvivesKilledPublisher(t *testing.T) {
	for _, point := range []string{"sealed", "renamed"} {
		t.Run(point, func(t *testing.T) {
			source, parent, sr := fixture(t)
			destination := prepare(t, parent)
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			checkpoint := filepath.Join(parent.Name(), "checkpoint.json")
			raw, _ := json.Marshal(sr)
			cmd := exec.Command(exe, "-test.run=^TestPublicationCrashHelper$")
			cmd.Env = append(os.Environ(), "PDR_PUBLICATION_CRASH=1", "PDR_SOURCE="+source.Name(), "PDR_DESTINATION="+destination.Name(), "PDR_SOURCE_RECEIPT="+string(raw), "PDR_CHECKPOINT="+checkpoint, "PDR_POINT="+point)
			var output bytes.Buffer
			cmd.Stdout = &output
			cmd.Stderr = &output
			if err = cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if cmd.ProcessState == nil {
					cmd.Process.Kill()
					cmd.Wait()
				}
			}()
			var receipt Receipt
			deadline := time.Now().Add(5 * time.Second)
			for {
				data, e := os.ReadFile(checkpoint)
				if e == nil && json.Unmarshal(data, &receipt) == nil {
					break
				}
				if time.Now().After(deadline) {
					cmd.Process.Kill()
					cmd.Wait()
					t.Fatal("publication checkpoint missing", e, output.String())
				}
				time.Sleep(10 * time.Millisecond)
			}
			blocked, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			err = Verify(blocked, destination, receipt)
			cancel()
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("cross-process publication lock missing", err)
			}
			if err = cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			if err = cmd.Wait(); err == nil {
				t.Fatal("publisher was not killed")
			}
			if point == "sealed" {
				if _, err = destination.Stat(receipt.Directory()); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("private candidate became public", err)
				}
				if err = Confirm(context.Background(), destination, receipt); !errors.Is(err, ErrConflict) {
					t.Fatal("partial publication guessed as complete", err)
				}
				if _, err = destination.Stat(pendingDirectory + "/" + sr.AttemptID); err != nil {
					t.Fatal("crash evidence erased", err)
				}
			} else if err = Confirm(context.Background(), destination, receipt); err != nil {
				t.Fatal("retained complete publication did not confirm", err)
			}
			if _, err = projectfiles.Verify(context.Background(), source, sr); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPublicationRejectsInvalidSourceBeforeCopy(t *testing.T) {
	source, parent, receipt := fixture(t)
	root := prepare(t, parent)
	ctx := context.Background()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Publish(cancelled, source, root, fixtureBinding, receipt); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := source.WriteFile(receipt.Candidate()+"/payload/www/index.html", []byte("xx"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Publish(ctx, source, root, fixtureBinding, receipt); !errors.Is(err, projectfiles.ErrIntegrity) {
		t.Fatal("tampered source copied", err)
	}
	if _, err := root.Stat(pendingDirectory + "/" + receipt.AttemptID); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rejected source reserved output", err)
	}
	invalid := fixtureBinding
	invalid.UID = 0
	if _, err := Provision(ctx, parent, invalid); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if err := os.Chmod(parent.Name(), 0777); err != nil {
		t.Fatal(err)
	}
	if _, err := Provision(ctx, parent, fixtureBinding); !errors.Is(err, ErrInvalid) {
		t.Fatal("writable deployment parent accepted", err)
	}
}
