// Package artifactzip defines the bounded ZIP format shared by the control plane and file stager.
package artifactzip

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxBytes = 32 << 20
const MaxExpandedBytes = 128 << 20
const MaxEntries = 2000

var ErrInvalid = errors.New("invalid artifact ZIP")
var deviceName = regexp.MustCompile(`^(CON|PRN|AUX|NUL|COM[1-9¹²³]|LPT[1-9¹²³])$`)

type Info struct {
	SHA256                string
	ExpandedSize          int64
	EntryCount, FileCount int
}
type Entry struct {
	Path      string
	Size      int64
	Directory bool
	Mode      fs.FileMode
}

// BoundedDirectory checks the entry count before archive/zip allocates its File slice. ZIP64,
// split archives and self-extracting prefixes are outside this initial format.
func BoundedDirectory(data []byte, maxEntries int) bool {
	if len(data) < 22 || !bytes.HasPrefix(data, []byte{'P', 'K', 3, 4}) {
		return false
	}
	end := -1
	for i := len(data) - 22; i >= max(0, len(data)-65557); i-- {
		if binary.LittleEndian.Uint32(data[i:i+4]) == 0x06054b50 && i+22+int(binary.LittleEndian.Uint16(data[i+20:i+22])) == len(data) {
			end = i
			break
		}
	}
	if end < 0 {
		return false
	}
	record := data[end:]
	count := int(binary.LittleEndian.Uint16(record[10:12]))
	size := uint64(binary.LittleEndian.Uint32(record[12:16]))
	offset := uint64(binary.LittleEndian.Uint32(record[16:20]))
	if count < 1 || count > maxEntries || binary.LittleEndian.Uint16(record[4:6]) != 0 || binary.LittleEndian.Uint16(record[6:8]) != 0 || int(binary.LittleEndian.Uint16(record[8:10])) != count || size > 4<<20 || offset+size != uint64(end) {
		return false
	}
	position := int(offset)
	for i := 0; i < count; i++ {
		if position+46 > end || binary.LittleEndian.Uint32(data[position:position+4]) != 0x02014b50 {
			return false
		}
		header := data[position : position+46]
		if binary.LittleEndian.Uint16(header[34:36]) != 0 || binary.LittleEndian.Uint32(header[20:24]) == 0xffffffff || binary.LittleEndian.Uint32(header[24:28]) == 0xffffffff || binary.LittleEndian.Uint32(header[42:46]) == 0xffffffff {
			return false
		}
		position += 46 + int(binary.LittleEndian.Uint16(header[28:30])) + int(binary.LittleEndian.Uint16(header[30:32])) + int(binary.LittleEndian.Uint16(header[32:34]))
		if position > end {
			return false
		}
	}
	return position == end
}

func PortableName(name string) bool {
	if name == "" || len(name) > 1024 || !utf8.ValidString(name) || strings.ContainsAny(name, `\:*?"<>|`) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	parts := strings.Split(name, "/")
	if len(parts) > 32 {
		return false
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || deviceName.MatchString(strings.ToUpper(strings.SplitN(part, ".", 2)[0])) {
			return false
		}
	}
	return true
}
func foldArchiveName(name string) string {
	return strings.Map(func(r rune) rune {
		min := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			if next < min {
				min = next
			}
		}
		return min
	}, name)
}

// Walk validates every entry, including its CRC and actual expanded size.
// Visit runs before whole-archive validation finishes: consumers MUST isolate
// writes and discard them on any error. A reader is valid only during Visit.
// The caller must not mutate data concurrently with Walk.
func Walk(ctx context.Context, data []byte, visit func(Entry, io.Reader) error) (Info, error) {
	var out Info
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if len(data) == 0 || len(data) > MaxBytes || !BoundedDirectory(data, MaxEntries) {
		return out, ErrInvalid
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(zr.File) == 0 || len(zr.File) > MaxEntries {
		return out, ErrInvalid
	}
	type node struct {
		name                string
		directory, explicit bool
	}
	nodes := map[string]node{}
	buffer := make([]byte, 32<<10)
	for _, f := range zr.File {
		if err = ctx.Err(); err != nil {
			return out, err
		}
		directory := f.FileInfo().IsDir()
		name := f.Name
		if directory {
			name = strings.TrimSuffix(name, "/")
		}
		if !PortableName(name) || f.Flags&1 != 0 || f.Method != zip.Store && f.Method != zip.Deflate || (!directory && !f.Mode().IsRegular()) || directory && (f.UncompressedSize64 != 0 || f.Mode()&fs.ModeType != fs.ModeDir) {
			return out, ErrInvalid
		}
		parts := strings.Split(name, "/")
		for i := range parts {
			prefix := strings.Join(parts[:i+1], "/")
			key := foldArchiveName(prefix)
			last := i == len(parts)-1
			isDir := !last || directory
			if old, ok := nodes[key]; ok {
				if old.name != prefix || !old.directory || !isDir || last && old.explicit {
					return out, ErrInvalid
				}
				if last {
					old.explicit = true
					nodes[key] = old
				}
			} else {
				nodes[key] = node{prefix, isDir, last}
			}
		}
		remaining := int64(MaxExpandedBytes) - out.ExpandedSize
		if f.UncompressedSize64 > uint64(remaining) {
			return out, ErrInvalid
		}
		rc, e := f.Open()
		if e != nil {
			return out, ErrInvalid
		}
		source := &contextReader{ctx: ctx, r: rc}
		limited := &io.LimitedReader{R: source, N: remaining + 1}
		if visit != nil {
			e = visit(Entry{name, int64(f.UncompressedSize64), directory, f.Mode()}, limited)
		}
		if e == nil {
			_, e = io.CopyBuffer(io.Discard, limited, buffer)
		}
		closeErr := rc.Close()
		if e != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			if source.readErr != nil || errors.Is(e, zip.ErrChecksum) || errors.Is(e, zip.ErrFormat) {
				return out, ErrInvalid
			}
			return out, e
		}
		n := remaining + 1 - limited.N
		if closeErr != nil || n != int64(f.UncompressedSize64) || n > remaining {
			return out, ErrInvalid
		}
		out.ExpandedSize += n
		if !directory {
			out.FileCount++
		}
	}
	if out.FileCount == 0 {
		return out, ErrInvalid
	}
	sum := sha256.Sum256(data)
	out.SHA256 = hex.EncodeToString(sum[:])
	out.EntryCount = len(zr.File)
	return out, ctx.Err()
}

type contextReader struct {
	ctx     context.Context
	r       io.Reader
	readErr error
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.r.Read(p)
	if err != nil && err != io.EOF {
		r.readErr = err
	}
	return n, err
}
