package projectrelease

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"io/fs"
	"strings"
	"testing"
)

func archiveFixture(t *testing.T, names []string, mode fs.FileMode) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, name := range names {
		h := &zip.FileHeader{Name: name, Method: zip.Store}
		h.SetMode(mode)
		f, e := w.CreateHeader(h)
		if e != nil {
			t.Fatal(e)
		}
		if !strings.HasSuffix(name, "/") {
			f.Write([]byte("artifact fixture"))
		}
	}
	if e := w.Close(); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}
func TestArtifactArchivePortablePathsAndIntegrity(t *testing.T) {
	for _, names := range [][]string{{"app/main.exe", "app/"}, {"中文/app.js"}, {"main.py"}} {
		if _, e := InspectArtifact(context.Background(), archiveFixture(t, names, 0644)); e != nil {
			t.Fatal(names, e)
		}
	}
	for _, names := range [][]string{{"../escape"}, {"/root"}, {`a\b`}, {"a/./b"}, {"a//b"}, {"C:/a"}, {"NUL.txt"}, {"COM1/data"}, {"file:stream"}, {"trailing. "}, {"app", "app/child"}, {"App/a", "app/b"}, {"a", "a"}, {"a/", "a/"}, {"only/"}} {
		if _, e := InspectArtifact(context.Background(), archiveFixture(t, names, 0644)); e == nil {
			t.Fatal("accepted", names)
		}
	}
	for _, mode := range []fs.FileMode{fs.ModeSymlink | 0777, fs.ModeNamedPipe | 0600, fs.ModeDevice | 0600} {
		if _, e := InspectArtifact(context.Background(), archiveFixture(t, []string{"link"}, mode)); e == nil {
			t.Fatal("special accepted", mode)
		}
	}
	valid := archiveFixture(t, []string{"app"}, 0644)
	if _, e := InspectArtifact(context.Background(), archiveFixture(t, []string{strings.Repeat("d/", 32) + "file"}, 0644)); e == nil {
		t.Fatal("excessive path depth accepted")
	}
	corrupted := bytes.Clone(valid)
	offset := bytes.Index(corrupted, []byte("artifact fixture"))
	corrupted[offset] ^= 1
	if _, e := InspectArtifact(context.Background(), corrupted); e == nil {
		t.Fatal("CRC corruption accepted")
	}
	count := bytes.Clone(valid)
	binary.LittleEndian.PutUint16(count[len(count)-12:], 2001)
	if _, e := InspectArtifact(context.Background(), count); e == nil {
		t.Fatal("unbounded directory accepted")
	}
	declared := bytes.Clone(valid)
	offset = bytes.Index(declared, []byte{'P', 'K', 1, 2})
	binary.LittleEndian.PutUint32(declared[offset+24:], MaxExpandedArtifact+1)
	if _, e := InspectArtifact(context.Background(), declared); e == nil {
		t.Fatal("expansion limit accepted")
	}
	if _, e := InspectArtifact(context.Background(), valid[:len(valid)-5]); e == nil {
		t.Fatal("truncated accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := InspectArtifact(ctx, valid); e == nil {
		t.Fatal("cancellation ignored")
	}
}
