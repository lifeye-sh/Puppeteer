package projecttaskoutput

import (
	"errors"
	"strings"

	"puppeteer/backend/internal/platform/artifactzip"
)

const (
	MaxFiles      = 32
	MaxFileBytes  = 4 << 20
	MaxTotalBytes = 16 << 20
)

var ErrUnsupported = errors.New("task result collection is unsupported on this system")

type File struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// ValidNames checks both member names and the directory tree they share.
func ValidNames(names []string) bool {
	return validNames(names, true)
}

func validNames(names []string, portableDirectories bool) bool {
	if len(names) > MaxFiles {
		return false
	}
	for i, name := range names {
		if !artifactzip.PortableName(name) {
			return false
		}
		for _, previous := range names[:i] {
			if conflict(name, previous, portableDirectories) {
				return false
			}
		}
	}
	return true
}

func conflict(a, b string, portableDirectories bool) bool {
	for {
		partA, tailA, moreA := strings.Cut(a, "/")
		partB, tailB, moreB := strings.Cut(b, "/")
		if !strings.EqualFold(partA, partB) {
			return false
		}
		// A shared directory must use the same spelling. A file cannot also
		// serve as a directory, even when the spelling is identical.
		if portableDirectories && partA != partB || !moreA || !moreB {
			return true
		}
		a, b = tailA, tailB
	}
}
