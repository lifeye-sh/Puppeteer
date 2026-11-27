package projecttaskoutput

import (
	"archive/zip"
	"encoding/binary"
)

// The runner writes one local record per central directory member with ordinary
// data descriptors and no path-override extensions. Verify both sets of names
// before redistributing a ZIP to tools that read the local records directly.
func localHeadersMatch(data []byte, files []*zip.File) bool {
	byData := make(map[int64]*zip.File, len(files))
	for _, f := range files {
		off, e := f.DataOffset()
		if e != nil || off < 0 || off > int64(len(data)) || byData[off] != nil || len(f.Extra) != 0 {
			return false
		}
		byData[off] = f
	}
	pos := 0
	for range files {
		if len(data)-pos < 30 {
			return false
		}
		h := data[pos : pos+30]
		if binary.LittleEndian.Uint32(h) != 0x04034b50 {
			return false
		}
		nameLen := int(binary.LittleEndian.Uint16(h[26:]))
		extra := binary.LittleEndian.Uint16(h[28:])
		start := pos + 30 + nameLen
		if extra != 0 || start > len(data) {
			return false
		}
		f := byData[int64(start)]
		if f == nil || string(data[pos+30:start]) != f.Name || binary.LittleEndian.Uint16(h[6:]) != f.Flags || binary.LittleEndian.Uint16(h[8:]) != f.Method || f.CompressedSize64 > uint64(len(data)-start) {
			return false
		}
		pos = start + int(f.CompressedSize64)
		if f.Flags&8 == 0 {
			if binary.LittleEndian.Uint32(h[14:]) != f.CRC32 || binary.LittleEndian.Uint32(h[18:]) != uint32(f.CompressedSize64) || binary.LittleEndian.Uint32(h[22:]) != uint32(f.UncompressedSize64) {
				return false
			}
			continue
		}
		if len(data)-pos >= 4 && binary.LittleEndian.Uint32(data[pos:]) == 0x08074b50 {
			pos += 4
		}
		if len(data)-pos < 12 {
			return false
		}
		if binary.LittleEndian.Uint32(data[pos:]) != f.CRC32 || binary.LittleEndian.Uint32(data[pos+4:]) != uint32(f.CompressedSize64) || binary.LittleEndian.Uint32(data[pos+8:]) != uint32(f.UncompressedSize64) {
			return false
		}
		pos += 12
	}
	return len(data)-pos >= 4 && binary.LittleEndian.Uint32(data[pos:]) == 0x02014b50
}
