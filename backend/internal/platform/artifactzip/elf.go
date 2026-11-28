package artifactzip

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
)

const ELFPrefixSize = 64 << 10

var ErrELFWindow = errors.New("ELF program header outside inspection window")

// ELFInterpreter reads the ELF64 little-endian program table without loading
// the image or following its interpreter path. An empty result means no PT_INTERP.
func ELFInterpreter(prefix []byte, size uint64) (string, error) {
	if len(prefix) < 64 || !bytes.HasPrefix(prefix, []byte("\x7fELF")) || prefix[4] != 2 || prefix[5] != 1 {
		return "", ErrInvalid
	}
	le := binary.LittleEndian
	start := le.Uint64(prefix[32:])
	width := uint64(le.Uint16(prefix[54:]))
	count := uint64(le.Uint16(prefix[56:]))
	if count == 0 {
		return "", nil
	}
	if width != 56 || start < 64 || start > size || count*width > size-start {
		return "", ErrInvalid
	}
	if start+count*width > uint64(len(prefix)) {
		return "", ErrELFWindow
	}
	var interpreter string
	for i := uint64(0); i < count; i++ {
		entry := prefix[start+i*width:]
		if elf.ProgType(le.Uint32(entry)) != elf.PT_INTERP {
			continue
		}
		offset, length := le.Uint64(entry[8:]), le.Uint64(entry[32:])
		if interpreter != "" || length < 2 || length > 4096 || offset > size || length > size-offset {
			return "", ErrInvalid
		}
		if offset+length > uint64(len(prefix)) {
			return "", ErrELFWindow
		}
		value := prefix[offset : offset+length]
		if value[len(value)-1] != 0 || bytes.IndexByte(value[:len(value)-1], 0) >= 0 {
			return "", ErrInvalid
		}
		interpreter = string(value[:len(value)-1])
	}
	return interpreter, nil
}

// Only these known loader paths are inspected on the host. Archive-controlled
// strings outside this set are never used for filesystem access.
func LinuxLoader(loader string) (arch, family string) {
	switch loader {
	case "/lib64/ld-linux-x86-64.so.2":
		return "amd64", "glibc"
	case "/lib/ld-linux-aarch64.so.1":
		return "arm64", "glibc"
	case "/lib/ld-musl-x86_64.so.1":
		return "amd64", "musl"
	case "/lib/ld-musl-aarch64.so.1":
		return "arm64", "musl"
	}
	return "", ""
}
