//go:build windows

package winjob

import (
	"context"
	"encoding/json"
	"errors"
	"golang.org/x/sys/windows"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func jobTestEnv(mode, ready string) []string {
	return []string{"SystemRoot=" + os.Getenv("SystemRoot"), "NT_WINJOB_HELPER=" + mode, "NT_WINJOB_READY=" + ready}
}
func jobTestSpec(t *testing.T, ready string) Spec {
	t.Helper()
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	return Spec{Executable: exe, Directory: filepath.Dir(ready), Arguments: []string{"-test.run=^TestJobNativeHelper$"}, Environment: jobTestEnv("child", ready), MaxProcesses: 8}
}
func TestJobNativeHelper(t *testing.T) {
	mode := os.Getenv("NT_WINJOB_HELPER")
	if mode == "" {
		return
	}
	ready := os.Getenv("NT_WINJOB_READY")
	if mode == "launcher" {
		p, e := Start(context.Background(), jobTestSpec(t, ready))
		if e != nil {
			t.Fatal(e)
		}
		defer p.Stop()
	} else if mode == "child" || mode == "child-exit" {
		exe, e := os.Executable()
		if e != nil {
			t.Fatal(e)
		}
		child := exec.Command(exe, "-test.run=^TestJobNativeHelper$")
		child.Env = jobTestEnv("leaf", ready)
		if e = child.Start(); e != nil {
			t.Fatal(e)
		}
		raw, _ := json.Marshal([]int{os.Getpid(), child.Process.Pid})
		if e = os.WriteFile(ready, raw, 0600); e != nil {
			t.Fatal(e)
		}
		if mode == "child-exit" {
			for {
				if _, e := os.Stat(ready + ".exit"); e == nil {
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
	} else if mode != "leaf" {
		t.Fatal("bad helper mode")
	}
	for {
		time.Sleep(20 * time.Millisecond)
	}
}
func jobProcessHandles(t *testing.T, ready string) []windows.Handle {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	var pids []int
	for {
		raw, e := os.ReadFile(ready)
		if e == nil && json.Unmarshal(raw, &pids) == nil && len(pids) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("child tree did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	var handles []windows.Handle
	for _, pid := range pids {
		h, e := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
		if e != nil {
			t.Fatal(e)
		}
		handles = append(handles, h)
		t.Cleanup(func() { windows.CloseHandle(h) })
	}
	return handles
}
func assertJobEnded(t *testing.T, handles []windows.Handle) {
	t.Helper()
	for _, h := range handles {
		state, e := windows.WaitForSingleObject(h, 5000)
		if e != nil || state != windows.WAIT_OBJECT_0 {
			t.Fatal("owned descendant survived", state, e)
		}
	}
}
func TestJobNativeCancellationKillsTree(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "ready.json")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p, e := Start(ctx, jobTestSpec(t, ready))
	if e != nil {
		t.Fatal(e)
	}
	defer p.Stop()
	handles := jobProcessHandles(t, ready)
	cancel()
	result := p.Wait()
	if result.Err != nil || !result.Cancelled {
		t.Fatal(result)
	}
	assertJobEnded(t, handles)
	if again := p.Stop(); again != result {
		t.Fatal("unstable repeated stop", again)
	}
}
func TestJobNativeLauncherDeathKillsTree(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "ready.json")
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	child := exec.Command(exe, "-test.run=^TestJobNativeHelper$")
	child.Env = jobTestEnv("launcher", ready)
	if e = child.Start(); e != nil {
		t.Fatal(e)
	}
	waited := false
	defer func() {
		if !waited {
			child.Process.Kill()
			child.Wait()
		}
	}()
	handles := jobProcessHandles(t, ready)
	if e = child.Process.Kill(); e != nil {
		t.Fatal(e)
	}
	child.Wait()
	waited = true
	assertJobEnded(t, handles)
}

func TestJobNativeParentExitClosesDescendants(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "ready.json")
	s := jobTestSpec(t, ready)
	s.Environment = jobTestEnv("child-exit", ready)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	p, e := Start(ctx, s)
	if e != nil {
		t.Fatal(e)
	}
	defer p.Stop()
	handles := jobProcessHandles(t, ready)
	if e = os.WriteFile(ready+".exit", nil, 0600); e != nil {
		t.Fatal(e)
	}
	result := p.Wait()
	if result.Err != nil || result.Cancelled || result.ExitCode != 0 {
		t.Fatal(result)
	}
	assertJobEnded(t, handles)
}

func TestJobNativeProcessLimit(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "ready.json")
	s := jobTestSpec(t, ready)
	s.MaxProcesses = 1
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p, e := Start(ctx, s)
	if e != nil {
		t.Fatal(e)
	}
	defer p.Stop()
	result := p.Wait()
	if result.Err != nil || result.Cancelled || result.ExitCode == 0 {
		t.Fatal("descendant cap failed", result)
	}
}
func TestJobInputAndCancelledStart(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "ready.json")
	s := jobTestSpec(t, ready)
	s.Environment = []string{"Path=a", "PATH=b"}
	if _, e := processInput(s); !errors.Is(e, ErrInvalid) {
		t.Fatal("case duplicate accepted", e)
	}
	s = jobTestSpec(t, ready)
	s.MaxProcesses = 129
	if _, e := processInput(s); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
	s = jobTestSpec(t, ready)
	s.Arguments = append(s.Arguments, "bad\x00argument")
	if _, e := processInput(s); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
	s = jobTestSpec(t, ready)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := Start(ctx, s); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for _, value := range []uint32{1, 128} {
		s.MaxProcesses = value
		if _, e := processInput(s); e != nil {
			t.Fatal(strconv.Itoa(int(value)), e)
		}
	}
}
