package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/pe"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projectrunner"
	"strings"
	"testing"
)

func provisioningPE() []byte {
	var b bytes.Buffer
	stub := make([]byte, 128)
	copy(stub, "MZ")
	binary.LittleEndian.PutUint32(stub[0x3c:], 128)
	b.Write(stub)
	b.WriteString("PE\x00\x00")
	binary.Write(&b, binary.LittleEndian, pe.FileHeader{Machine: pe.IMAGE_FILE_MACHINE_AMD64, SizeOfOptionalHeader: 240, Characteristics: pe.IMAGE_FILE_EXECUTABLE_IMAGE})
	binary.Write(&b, binary.LittleEndian, pe.OptionalHeader64{Magic: 0x20b, AddressOfEntryPoint: 1, Subsystem: pe.IMAGE_SUBSYSTEM_WINDOWS_CUI, NumberOfRvaAndSizes: 16})
	return b.Bytes()
}
func TestWindowsProvisioningValidatesBatchBeforeWrites(t *testing.T) {
	for _, kind := range []string{"valid", "empty", "hash", "arch", "second-hash", "canceled", "failure"} {
		t.Run(kind, func(t *testing.T) {
			c, _ := windowsPreparationFixture(t)
			raw := provisioningPE()
			sum := sha256.Sum256(raw)
			c.WindowsServiceUnits[0].Scope.WrapperSHA256 = hex.EncodeToString(sum[:])
			platform := projectrunner.Platform{OS: "windows", Architecture: "amd64"}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch kind {
			case "empty":
				raw = nil
			case "hash":
				c.WindowsServiceUnits[0].Scope.WrapperSHA256 = strings.Repeat("0", 64)
			case "arch":
				platform.Architecture = "arm64"
			case "canceled":
				cancel()
			case "second-hash":
				u := c.WindowsServiceUnits[0]
				u.Root = `C:\PDR\other-private`
				u.Scope.Owner.UnitID = uuid.NewString()
				u.Scope.Binding.Owner.UnitID = u.Scope.Owner.UnitID
				u.Scope.PublicationRoot = `C:\PDR\other-public`
				u.Scope.WrapperExecutable = u.Scope.PublicationRoot + `\` + u.Scope.Binding.Directory() + `\nt-app-runner.exe`
				u.Scope.WrapperSHA256 = strings.Repeat("0", 64)
				c.WindowsServiceUnits = append(c.WindowsServiceUnits, u)
			}
			calls := 0
			sentinel := errors.New("provision failed")
			err := provisionWindowsServiceUnits(ctx, c, raw, platform, func(context.Context, WindowsServiceUnit, []byte) error {
				calls++
				if kind == "failure" {
					return sentinel
				}
				return nil
			})
			if kind == "valid" {
				if err != nil || calls != 1 {
					t.Fatal(err, calls)
				}
			} else if kind == "failure" {
				if !errors.Is(err, sentinel) || calls != 1 {
					t.Fatal(err, calls)
				}
			} else if err == nil || calls != 0 {
				t.Fatal("invalid batch reached filesystem", err, calls)
			}
		})
	}
}
