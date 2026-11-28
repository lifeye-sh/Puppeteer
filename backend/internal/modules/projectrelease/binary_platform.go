package projectrelease

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"path"
	"puppeteer/backend/internal/platform/artifactzip"
	"puppeteer/backend/internal/platform/fault"
	"strings"
)

const binaryHeaderLimit = artifactzip.ELFPrefixSize

type headerCapture struct{ data []byte }

func (w *headerCapture) Write(p []byte) (int, error) {
	n := len(p)
	if len(w.data) < binaryHeaderLimit {
		w.data = append(w.data, p[:min(len(p), binaryHeaderLimit-len(w.data))]...)
	}
	return n, nil
}

type BinaryEvidence struct {
	Path         string `json:"path"`
	Format       string `json:"format"`
	Architecture string `json:"architecture"`
	OS           string `json:"os"`
	Status       string `json:"status"`
	Note         string `json:"note"`
}
type PlatformReport struct {
	Version       int              `json:"version"`
	Status        string           `json:"status"`
	ScannedFiles  int              `json:"scannedFiles"`
	BinaryFiles   int              `json:"binaryFiles"`
	ReviewFiles   int              `json:"reviewFiles"`
	ConflictFiles int              `json:"conflictFiles"`
	FirstConflict string           `json:"firstConflict,omitempty"`
	Findings      []BinaryEvidence `json:"findings"`
	Truncated     bool             `json:"truncated"`
}
type PlatformMismatchError struct{ Path string }

func (e *PlatformMismatchError) Error() string {
	return fmt.Sprintf("制品文件 %q 的二进制头与声明平台冲突，或原生文件头无效；请核对系统、架构及打包内容", e.Path)
}
func (*PlatformMismatchError) Unwrap() error { return fault.Invalid }

// Header evidence only: never load/execute binaries or infer runtime readiness.
// Keep all evidence for policy evaluation; only the persisted/displayed list is capped.
func inspectBinary(name string, b []byte, size int64) *BinaryEvidence {
	e := &BinaryEvidence{Path: name, Status: "identified"}
	invalid := func() *BinaryEvidence {
		e.Status = "invalid"
		e.Note = "原生文件头截断或结构无效"
		return e
	}
	if bytes.HasPrefix(b, []byte{0x7f, 'E', 'L', 'F'}) {
		e.Format = "ELF"
		if len(b) < 52 || b[6] != 1 || (b[4] != 1 && b[4] != 2) || (b[5] != 1 && b[5] != 2) {
			return invalid()
		}
		var order binary.ByteOrder = binary.LittleEndian
		if b[5] == 2 {
			order = binary.BigEndian
		}
		header, ehsize := 52, 40
		if b[4] == 2 {
			header, ehsize = 64, 52
		}
		if len(b) < header || order.Uint16(b[ehsize:]) != uint16(header) || order.Uint32(b[20:]) != 1 {
			return invalid()
		}
		machine := order.Uint16(b[18:])
		switch machine {
		case 62:
			e.Architecture = "amd64"
		case 183:
			e.Architecture = "arm64"
		case 3:
			e.Architecture = "386"
		case 40:
			e.Architecture = "arm"
		default:
			e.Architecture = fmt.Sprintf("machine-%d", machine)
		}
		if (machine == 62 || machine == 183) && b[4] != 2 {
			return invalid()
		}
		if b[5] != 1 {
			e.Status = "invalid"
			e.Note = "当前发布范围不支持大端 ELF"
			return e
		}
		kind := order.Uint16(b[16:])
		if kind != 2 && kind != 3 {
			e.Status = "review"
			e.Note = "非可执行文件/共享对象，需人工复核"
			return e
		}
		if b[7] == 0 || b[7] == 3 {
			e.OS = "elf"
			e.Note = "ELF 头证据；System V/Linux ABI 标记不证明 Linux 依赖兼容"
			if b[4] == 2 {
				loader, err := artifactzip.ELFInterpreter(b,uint64(size))
				switch {
				case err == artifactzip.ErrELFWindow:
					e.Status,e.Note = "review","动态加载器信息超出检查窗口，需在目标核对"
				case err != nil:
					return invalid()
				case loader != "":
					arch,family:=artifactzip.LinuxLoader(loader)
					switch {
					case arch=="":
						e.Status,e.Note="review","使用非标准 ELF 动态加载器，需要在目标核对"
					case arch!=e.Architecture:
						e.Status,e.Note="invalid","ELF 动态加载器与机器架构冲突"
					default:
						e.Note="需要 "+arch+" "+family+" 动态加载器 "+loader+"，依赖库版本需在目标核对"
					}
				}
			}
		} else {
			e.OS = "other-abi"
			e.Note = fmt.Sprintf("非当前 Linux 范围的 ELF ABI：%d", b[7])
		}
		return e
	}
	if bytes.HasPrefix(b, []byte{'M', 'Z'}) {
		e.Format = "PE"
		if len(b) < 64 {
			return invalid()
		}
		offset := uint64(binary.LittleEndian.Uint32(b[60:64]))
		if offset < 64 || offset+24 > uint64(size) {
			return invalid()
		}
		if offset+24 > uint64(len(b)) {
			e.Status = "review"
			e.Note = "PE 头超出 64 KiB 检查窗口"
			return e
		}
		p := int(offset)
		if !bytes.Equal(b[p:p+4], []byte{'P', 'E', 0, 0}) {
			return invalid()
		}
		machine := binary.LittleEndian.Uint16(b[p+4:])
		if binary.LittleEndian.Uint16(b[p+22:])&2 == 0 {
			return invalid()
		}
		sections := int(binary.LittleEndian.Uint16(b[p+6:]))
		optional := int(binary.LittleEndian.Uint16(b[p+20:]))
		start := p + 24
		if sections < 1 || sections > 96 || optional < 2 || uint64(start+optional+sections*40) > uint64(size) {
			return invalid()
		}
		if start+optional > len(b) {
			e.Status = "review"
			e.Note = "PE 可选头超出 64 KiB 检查窗口"
			return e
		}
		h := b[start : start+optional]
		magic := binary.LittleEndian.Uint16(h)
		dirs := 0
		switch magic {
		case 0x10b:
			dirs = 96
		case 0x20b:
			dirs = 112
		default:
			return invalid()
		}
		if len(h) < dirs {
			return invalid()
		}
		number := uint64(binary.LittleEndian.Uint32(h[dirs-4:]))
		if number > uint64((len(h)-dirs)/8) {
			return invalid()
		}
		if number > 14 {
			clr := h[dirs+14*8 : dirs+15*8]
			rva, length := binary.LittleEndian.Uint32(clr), binary.LittleEndian.Uint32(clr[4:])
			if (rva == 0) != (length == 0) {
				return invalid()
			}
			if rva != 0 {
				if length < 72 {
					return invalid()
				}
				e.Format = "managed-pe"
				e.Status = "review"
				e.Note = "含 CLR 目录；未解析托管标志、ReadyToRun 或原生依赖，不推断 AnyCPU/目标系统"
				return e
			}
		}
		switch machine {
		case 0x8664:
			e.Architecture = "amd64"
		case 0xaa64:
			e.Architecture = "arm64"
		case 0x14c:
			e.Architecture = "386"
		default:
			e.Architecture = fmt.Sprintf("machine-0x%x", machine)
		}
		if (machine == 0x8664 || machine == 0xaa64) && magic != 0x20b {
			return invalid()
		}
		subsystem := binary.LittleEndian.Uint16(h[68:])
		if subsystem != 2 && subsystem != 3 {
			e.Status = "review"
			e.Note = fmt.Sprintf("非普通 Windows GUI/Console 子系统：%d", subsystem)
			return e
		}
		e.OS = "windows"
		e.Note = "原生 PE 文件头；未验证导入依赖、签名或可运行性"
		return e
	}
	lower := strings.ToLower(path.Base(name))
	if strings.HasSuffix(lower, ".exe") || strings.HasSuffix(lower, ".dll") || strings.HasSuffix(lower, ".so") || strings.Contains(lower, ".so.") || strings.HasSuffix(lower, ".node") {
		e.Format = "unrecognized"
		e.Status = "review"
		e.Note = "原生文件扩展名但未识别 PE/ELF 文件头"
		return e
	}
	return nil
}
func BuildPlatformReport(info ArchiveInfo, targetOS, targetArch string) PlatformReport {
	out := PlatformReport{Version: 1, Status: "no-native-evidence", ScannedFiles: info.FileCount, Findings: []BinaryEvidence{}}
	for _, item := range info.Binaries {
		if item.Format == "PE" || item.Format == "ELF" {
			out.BinaryFiles++
		}
		conflict := item.Status == "invalid" || item.Architecture != "" && item.Architecture != targetArch || item.OS == "windows" && targetOS != "windows" || item.OS == "elf" && targetOS != "linux" || item.OS == "other-abi"
		if conflict {
			out.ConflictFiles++
			if out.FirstConflict == "" {
				out.FirstConflict = item.Path
			}
			item.Status = "conflict"
		} else if item.Status == "review" {
			out.ReviewFiles++
		}
		if len(out.Findings) < 50 {
			out.Findings = append(out.Findings, item)
		} else {
			out.Truncated = true
		}
	}
	if out.BinaryFiles > 0 {
		out.Status = "headers-match"
	}
	if out.ReviewFiles > 0 {
		out.Status = "needs-review"
	}
	if out.ConflictFiles > 0 {
		out.Status = "conflict"
	}
	return out
}
func (r PlatformReport) Validate() error {
	if r.Status == "conflict" {
		return &PlatformMismatchError{Path: r.FirstConflict}
	}
	return nil
}
