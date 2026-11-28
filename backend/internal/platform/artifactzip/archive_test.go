package artifactzip

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

func fixture(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	f, e := w.CreateHeader(&zip.FileHeader{Name: "app", Method: zip.Store})
	if e != nil {
		t.Fatal(e)
	}
	f.Write([]byte("archive-data"))
	if e = w.Close(); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}
func TestWalkDrainsPartialVisitorsAndValidatesCRC(t *testing.T) {
	data := fixture(t)
	visit := func(entry Entry, r io.Reader) error {
		if entry.Path != "app" {
			t.Fatal(entry)
		}
		_, e := io.CopyN(io.Discard, r, 1)
		return e
	}
	info, e := Walk(context.Background(), data, visit)
	if e != nil || info.ExpandedSize != 12 || info.FileCount != 1 {
		t.Fatal(info, e)
	}
	data[bytes.Index(data, []byte("archive-data"))+5] ^= 1
	if _, e = Walk(context.Background(), data, visit); !errors.Is(e, ErrInvalid) {
		t.Fatal("partial consumer bypassed CRC", e)
	}
}
func TestWalkPreservesConsumerError(t *testing.T) {
	diskError := errors.New("disk fixture failure")
	if _, e := Walk(context.Background(), fixture(t), func(Entry, io.Reader) error { return diskError }); !errors.Is(e, diskError) {
		t.Fatal(e)
	}
}

func TestCorruptDeflateIsArchiveError(t *testing.T) {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	f, e := w.CreateHeader(&zip.FileHeader{Name: "app", Method: zip.Deflate})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.Write([]byte("compressed contents")); e != nil {
		t.Fatal(e)
	}
	if e = w.Close(); e != nil {
		t.Fatal(e)
	}
	data := b.Bytes()
	offset := 30 + int(binary.LittleEndian.Uint16(data[26:])) + int(binary.LittleEndian.Uint16(data[28:]))
	data[offset] = 7 // DEFLATE BTYPE=3 is reserved and must fail before CRC.
	for _, visit := range []func(Entry, io.Reader) error{nil, func(_ Entry, r io.Reader) error { _, e := io.Copy(io.Discard, r); return e }} {
		if _, e = Walk(context.Background(), data, visit); !errors.Is(e, ErrInvalid) {
			t.Fatal("decompression error not classified as invalid ZIP", e)
		}
	}
}
