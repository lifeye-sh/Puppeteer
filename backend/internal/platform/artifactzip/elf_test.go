package artifactzip

import (
	"encoding/binary"
	"errors"
	"testing"
)

func TestELFLoaderEvidence(t *testing.T) {
	loader := "/lib64/ld-linux-x86-64.so.2"
	b := make([]byte, 160+len(loader)+1)
	copy(b, "\x7fELF\x02\x01")
	le := binary.LittleEndian
	le.PutUint64(b[32:], 64)
	le.PutUint16(b[54:], 56)
	le.PutUint16(b[56:], 1)
	le.PutUint32(b[64:], 3)
	le.PutUint64(b[72:], 160)
	le.PutUint64(b[96:], uint64(len(loader)+1))
	copy(b[160:], loader)
	got, err := ELFInterpreter(b, uint64(len(b)))
	if err != nil || got != loader {
		t.Fatal(got, err)
	}
	if _, err = ELFInterpreter(b[:125], uint64(len(b))); !errors.Is(err, ErrELFWindow) {
		t.Fatal(err)
	}
	b[len(b)-1] = 1
	if _, err = ELFInterpreter(b, uint64(len(b))); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	le.PutUint64(b[72:], ^uint64(0))
	if _, err = ELFInterpreter(b, uint64(len(b))); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if arch, _ := LinuxLoader("/tmp/other"); arch != "" {
		t.Fatal("unrecognized loader")
	}
}
