//go:build windows

package projectwindowsjob

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"

	"github.com/google/uuid"
	"golang.org/x/sys/windows"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectscm"
	"puppeteer/backend/internal/platform/projectwrapper"
)

func TestWindowsRuntimePreparationConsumerAndFence(t *testing.T) {
	ctx := context.Background()
	s, q, _, _, _, d := prepareFixture(t)
	s.RuntimeConsumerUnit = uuid.NewString()
	s.RuntimeConsumerName = "consumer"
	s.NativeExecutable = "runtime.exe"
	var err error
	if s.NativeWorkingDirectory, err = windows.GetSystemDirectory(); err != nil {
		t.Fatal(err)
	}
	s.WrapperExecutable = ""
	s.WrapperSHA256 = ""
	if s.Binding.ReaderSID, err = projectscm.ReservedSID(ctx, s.readerIdentity()); err != nil {
		t.Fatal(err)
	}
	if err = verifyReservedScope(ctx, s); err != nil {
		t.Fatal(err)
	}
	wrong := s
	wrong.RuntimeConsumerUnit = uuid.NewString()
	if verifyReservedScope(ctx, wrong) == nil {
		t.Fatal("accepted another consumer")
	}
	_, journal := userStore(t, s)
	preparation := preparationDisk{journal.tree, s}
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	archive := zip.NewWriter(&b)
	file, err := archive.Create(s.NativeExecutable)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write(binary); err != nil {
		t.Fatal(err)
	}
	if err = archive.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b.Bytes())
	q.Files.ArtifactSHA256 = hex.EncodeToString(sum[:])
	q.Files.ArtifactSize = int64(b.Len())
	q.Health = projectprocess.Health{Kind: "none"}
	q.Program = projectwrapper.Program{Executable: s.NativeExecutable, WorkingDirectory: ".", Arguments: []string{}, Environment: []string{}, MaxProcesses: 1}
	for attempt := 1; attempt <= 2; attempt++ {
		q.Files.Binding.RequestID = uuid.NewString()
		q.Files.Binding.LeaseEpoch = int64(attempt)
		d.q.Files = q.Files
		setVersion(s, &d.q)
		v := &d.q.Desired
		v.Health = q.Health
		v.Spec = nativeSpec(s, v.Publication, nil)
		def, err := projectscm.Render(v.Spec)
		if err != nil {
			t.Fatal(err)
		}
		v.ConfigSHA256 = def.Receipt.SHA256
		d.s = s
		prepared, err := prepare(ctx, s, q, b.Bytes(), journal, preparation, d, allow)
		if err != nil {
			t.Fatal(err)
		}
		state, err := inspectPreparation(ctx, s, q.Query(), journal, preparation, allow)
		if err != nil || state.ExecutionState != "" || state.State != "ready" {
			t.Fatal(state, err)
		}
		rc, err := NewPreparedReceipt(s, q, prepared, state)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = rc.Execution(q, s); err == nil {
			t.Fatal("SCM execution permitted")
		}
		if _, err = apply(ctx, s, prepared, journal, &fakeDriver{}, allow); err == nil {
			t.Fatal("direct SCM execution permitted")
		}
		prior := len(d.calls)
		if _, err = prepare(ctx, s, q, b.Bytes(), journal, preparation, d, allow); err != nil || len(d.calls) != prior+1 || d.calls[prior] != "verify" {
			t.Fatal("replay was not read-only", err)
		}
	}
}
