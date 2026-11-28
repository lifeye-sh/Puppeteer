package projectrelease

import (
	"context"
	"errors"
	"io"
	"puppeteer/backend/internal/platform/artifactzip"
	"puppeteer/backend/internal/platform/fault"
)

const MaxArtifact = artifactzip.MaxBytes
const MaxExpandedArtifact = artifactzip.MaxExpandedBytes
const ArtifactChunk = 1 << 20
const ProjectArtifactQuota = 256 << 20
const GlobalArtifactQuota = 2 << 30
const MaxArtifacts = 100

type ArchiveInfo struct {
	SHA256       string
	ExpandedSize int64
	EntryCount   int
	FileCount    int
	Binaries     []BinaryEvidence
}

func portableArchiveName(name string) bool { return artifactzip.PortableName(name) }

// InspectArtifact adds platform evidence to the shared bounded ZIP validation.
func InspectArtifact(ctx context.Context, data []byte) (ArchiveInfo, error) {
	var out ArchiveInfo
	info, err := artifactzip.Walk(ctx, data, func(entry artifactzip.Entry, reader io.Reader) error {
		if entry.Directory {
			return nil
		}
		capture := &headerCapture{}
		if _, e := io.Copy(capture, reader); e != nil {
			return e
		}
		if evidence := inspectBinary(entry.Path, capture.data, entry.Size); evidence != nil {
			out.Binaries = append(out.Binaries, *evidence)
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, artifactzip.ErrInvalid) {
			err = fault.Invalid
		}
		return ArchiveInfo{}, err
	}
	out.SHA256, out.ExpandedSize, out.EntryCount, out.FileCount = info.SHA256, info.ExpandedSize, info.EntryCount, info.FileCount
	return out, nil
}
