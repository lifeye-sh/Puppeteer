//go:build linux

package projectfilejob

import (
	"context"
	"os"
	"puppeteer/backend/internal/platform/projectcompose"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectrunner"
)

type composeRunner interface {
	Remove(context.Context, projectcompose.Identity, string, projectcompose.Config) error
	VerifyAbsent(context.Context, projectcompose.Identity, string, projectcompose.Config) error
	Preflight(context.Context, string, projectcompose.Config, projectprocess.Health) error
	Apply(context.Context, projectcompose.Identity, string, projectcompose.Config, *projectcompose.Config) (projectcompose.Status, error)
	VerifyReady(context.Context, projectcompose.Identity, string, projectcompose.Config, projectprocess.Health) error
}

func readCurrentCompose(root *os.Root, id projectcompose.Identity, q projectrunner.FileRequest) (*projectcompose.Config, error) {
	f, e := root.Open("current/" + projectcompose.ManifestName)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	cfg, e := projectcompose.ConfigFromManifest(f, id, q.Platform.Architecture, q.Compose.DefinitionSHA256)
	return &cfg, e
}

func lastHealthyCompose(root *os.Root, id projectcompose.Identity, records []Record) (*projectcompose.Config, projectrunner.FileRequest, error) {
	for i := len(records) - 1; i >= 0; i-- {
		r := records[i]
		if r.State != projectrunner.Succeeded {
			continue
		}
		if r.Candidate == nil || r.Retirement != "" || r.Request.Compose == nil {
			return nil, r.Request, ErrInvalid
		}
		f, err := root.Open("files/" + r.Candidate.Candidate() + "/payload/" + projectcompose.ManifestName)
		if err != nil {
			return nil, r.Request, err
		}
		defer f.Close()
		cfg, err := projectcompose.ConfigFromManifest(f, id, r.Request.Platform.Architecture, r.Request.Compose.DefinitionSHA256)
		return &cfg, r.Request, err
	}
	return nil, projectrunner.FileRequest{}, nil
}
