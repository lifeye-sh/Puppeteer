package projectrelease

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func elfHeader(machine uint16) []byte {
	b := make([]byte, 64)
	copy(b, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0})
	binary.LittleEndian.PutUint16(b[16:], 2)
	binary.LittleEndian.PutUint16(b[18:], machine)
	binary.LittleEndian.PutUint32(b[20:], 1)
	binary.LittleEndian.PutUint16(b[52:], 64)
	return b
}
func peHeader(machine uint16, managed bool) []byte {
	b := make([]byte, 512)
	copy(b, "MZ")
	binary.LittleEndian.PutUint32(b[60:], 128)
	copy(b[128:], []byte{'P', 'E', 0, 0})
	binary.LittleEndian.PutUint16(b[132:], machine)
	binary.LittleEndian.PutUint16(b[134:], 1)
	binary.LittleEndian.PutUint16(b[148:], 240)
	binary.LittleEndian.PutUint16(b[150:], 2)
	binary.LittleEndian.PutUint16(b[152:], 0x20b)
	binary.LittleEndian.PutUint16(b[220:], 3)
	binary.LittleEndian.PutUint32(b[260:], 16)
	clrOffset := 376
	if machine == 0x14c {
		binary.LittleEndian.PutUint16(b[148:], 224)
		binary.LittleEndian.PutUint16(b[152:], 0x10b)
		binary.LittleEndian.PutUint32(b[260:], 0)
		binary.LittleEndian.PutUint32(b[244:], 16)
		clrOffset = 360
	}
	if managed {
		binary.LittleEndian.PutUint32(b[clrOffset:], 4096)
		binary.LittleEndian.PutUint32(b[clrOffset+4:], 72)
	}
	return b
}
func reportFor(t *testing.T, b []byte, os, arch string) PlatformReport {
	t.Helper()
	e := inspectBinary("app", b, int64(len(b)))
	if e == nil {
		t.Fatal("missing evidence")
	}
	return BuildPlatformReport(ArchiveInfo{FileCount: 1, Binaries: []BinaryEvidence{*e}}, os, arch)
}
func TestArtifactBinaryHeadersAndPolicy(t *testing.T) {
	mixed := ArchiveInfo{FileCount: 2, Binaries: []BinaryEvidence{*inspectBinary("app", elfHeader(62), 64), *inspectBinary("lib.dll", peHeader(0x8664, false), 512)}}
	if r := BuildPlatformReport(mixed, "linux", "amd64"); r.ConflictFiles != 1 || r.BinaryFiles != 2 {
		t.Fatal("mixed platforms", r)
	}
	mixed.Binaries[1] = *inspectBinary("lib.dll", peHeader(0x14c, true), 512)
	if r := BuildPlatformReport(mixed, "linux", "amd64"); r.Status != "needs-review" {
		t.Fatal("managed uncertainty hidden", r)
	}
	for _, tc := range []struct {
		name            string
		data            []byte
		os, arch, state string
	}{
		{"elf-amd", elfHeader(62), "linux", "amd64", "headers-match"}, {"elf-arm", elfHeader(183), "linux", "arm64", "headers-match"},
		{"elf-windows", elfHeader(62), "windows", "amd64", "conflict"}, {"wrong-arch", elfHeader(183), "linux", "amd64", "conflict"},
		{"pe-amd", peHeader(0x8664, false), "windows", "amd64", "headers-match"}, {"pe-arm", peHeader(0xaa64, false), "windows", "arm64", "headers-match"},
		{"pe-linux", peHeader(0x8664, false), "linux", "amd64", "conflict"}, {"pe-386", peHeader(0x14c, false), "windows", "amd64", "conflict"},
		{"managed-linux", peHeader(0x14c, true), "linux", "arm64", "needs-review"}, {"managed-windows", peHeader(0x8664, true), "windows", "amd64", "needs-review"},
		{"elf-truncated", []byte{0x7f, 'E', 'L', 'F'}, "linux", "amd64", "conflict"}, {"pe-truncated", []byte("MZ"), "windows", "amd64", "conflict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := reportFor(t, tc.data, tc.os, tc.arch)
			if r.Status != tc.state {
				t.Fatal(r)
			}
			if (r.Validate() != nil) != (tc.state == "conflict") {
				t.Fatal("policy", r)
			}
		})
	}
	foreign := elfHeader(62)
	foreign[7] = 9
	if reportFor(t, foreign, "linux", "amd64").Status != "conflict" {
		t.Fatal("foreign ABI")
	}
	invalid := peHeader(0x8664, false)
	binary.LittleEndian.PutUint32(invalid[60:], 0xffffffff)
	if reportFor(t, invalid, "windows", "amd64").Status != "conflict" {
		t.Fatal("overflow offset")
	}
	truncated := peHeader(0x8664, false)
	binary.LittleEndian.PutUint16(truncated[148:], 1)
	if reportFor(t, truncated, "windows", "amd64").Status != "conflict" {
		t.Fatal("short optional header")
	}
	distant := make([]byte, 128<<10)
	copy(distant, "MZ")
	binary.LittleEndian.PutUint32(distant[60:], 70<<10)
	e := inspectBinary("large.exe", distant[:binaryHeaderLimit], int64(len(distant)))
	if e.Status != "review" {
		t.Fatal(e)
	}
	if inspectBinary("app.js", []byte("console.log('hi')"), 17) != nil {
		t.Fatal("script inferred native")
	}
	if e := inspectBinary("native.node", []byte("other"), 5); e.Status != "review" {
		t.Fatal(e)
	}
	report := BuildPlatformReport(ArchiveInfo{FileCount: 1}, "linux", "amd64")
	if report.Status != "no-native-evidence" || report.Findings == nil {
		t.Fatal(report)
	}
	info := ArchiveInfo{FileCount: 51}
	for range 50 {
		info.Binaries = append(info.Binaries, *inspectBinary("app", elfHeader(62), 64))
	}
	info.Binaries = append(info.Binaries, *inspectBinary("wrong", elfHeader(183), 64))
	r := BuildPlatformReport(info, "linux", "amd64")
	if !r.Truncated || len(r.Findings) != 50 || r.ConflictFiles != 1 || r.Status != "conflict" || r.FirstConflict != "wrong" {
		t.Fatal("truncation bypass", r)
	}
	capture := &headerCapture{}
	capture.Write(make([]byte, 100000))
	if len(capture.data) != binaryHeaderLimit {
		t.Fatal("capture unbounded")
	}
	// Short/malformed native headers must not panic on untrusted offsets.
	for n := 0; n < 512; n++ {
		b := bytes.Repeat([]byte{0xff}, n)
		copy(b, "MZ")
		inspectBinary("app", b, int64(n))
		copy(b, []byte{0x7f, 'E', 'L', 'F'})
		inspectBinary("app", b, int64(n))
	}
}
func TestArtifactActualCrossCompiledGoHeaders(t *testing.T) {
	dir := os.Getenv("NT_PDR_BINARY_FIXTURES")
	if dir == "" {
		t.Skip("cross-compiled fixtures required")
	}
	for _, target := range []struct{ os, arch string }{{"linux", "amd64"}, {"linux", "arm64"}, {"windows", "amd64"}, {"windows", "arm64"}} {
		data, err := os.ReadFile(filepath.Join(dir, target.os+"-"+target.arch))
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		f, _ := z.Create("app")
		f.Write(data)
		if err = z.Close(); err != nil {
			t.Fatal(err)
		}
		info, err := InspectArtifact(context.Background(), b.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		r := BuildPlatformReport(info, target.os, target.arch)
		if r.Status != "headers-match" || r.BinaryFiles != 1 {
			t.Fatal(target, r)
		}
	}
}
