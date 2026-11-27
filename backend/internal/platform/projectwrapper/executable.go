package projectwrapper

import (
	"bytes"
	"crypto/sha256"
	"debug/pe"
	"encoding/hex"
)

const MaxExecutableBytes = 128 << 20

// ValidateExecutable checks a locally trusted wrapper before provisioning can
// make any filesystem changes. It does not authenticate the source of the hash.
func ValidateExecutable(raw []byte, expected, architecture string) error {
	return validateExecutable(raw, expected, architecture)
}

// validateExecutable checks the locally pinned wrapper distribution. The hash
// must come from local provisioning, never from an uploaded application's claim.
func validateExecutable(raw []byte, expected, architecture string) error {
	if len(raw) == 0 || len(raw) > MaxExecutableBytes || !hashPattern.MatchString(expected) {
		return ErrInvalid
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != expected {
		return ErrIntegrity
	}
	image, e := pe.NewFile(bytes.NewReader(raw))
	if e != nil {
		return ErrInvalid
	}
	defer image.Close()
	machine := uint16(0)
	switch architecture {
	case "amd64":
		machine = pe.IMAGE_FILE_MACHINE_AMD64
	case "arm64":
		machine = pe.IMAGE_FILE_MACHINE_ARM64
	default:
		return ErrInvalid
	}
	header, ok := image.OptionalHeader.(*pe.OptionalHeader64)
	if image.Machine != machine || image.Characteristics&pe.IMAGE_FILE_EXECUTABLE_IMAGE == 0 || image.Characteristics&pe.IMAGE_FILE_DLL != 0 || !ok || header.AddressOfEntryPoint == 0 || header.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_CUI {
		return ErrInvalid
	}
	return nil
}
