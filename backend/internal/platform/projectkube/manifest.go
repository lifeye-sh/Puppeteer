// Package projectkube performs narrowly scoped Deployment image rollouts.
package projectkube

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"

	"github.com/google/uuid"
)

var (
	ErrManifest  = errors.New("invalid Kubernetes release manifest")
	ErrGrant     = errors.New("cluster target is not authorized")
	ErrOwnership = errors.New("deployment identity or image differs from approved workload")
	ErrCluster   = errors.New("Kubernetes API unavailable")
	label        = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
	repo         = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*(:[0-9]{1,5})?(/[a-z0-9]+([._-][a-z0-9]+)*)+$`)
	digest       = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

type Target struct {
	AssetID    string `json:"assetId"`
	Cluster    string `json:"cluster"`
	Namespace  string `json:"namespace"`
	Deployment string `json:"deployment"`
	Container  string `json:"container"`
	Image      string `json:"image"`
}

func validID(s string) bool {
	id, e := uuid.Parse(s)
	return e == nil && id != uuid.Nil && id.String() == s
}
func validName(s string) bool {
	if len(s) > 253 {
		return false
	}
	for _, p := range strings.Split(s, ".") {
		if !label.MatchString(p) {
			return false
		}
	}
	return true
}
func pinnedImage(s string) (string, bool) {
	name, hash, found := strings.Cut(s, "@")
	return name, len(s) <= 400 && found && repo.MatchString(name) && digest.MatchString(hash)
}
func strict(data []byte, out any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return ErrManifest
	}
	return nil
}
func ReadManifest(data []byte, assets []string) ([]Target, error) {
	if len(data) > 128<<10 {
		return nil, ErrManifest
	}
	z, e := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if e != nil || len(z.File) != 1 {
		return nil, ErrManifest
	}
	file := z.File[0]
	if file.Name != "kubernetes-release.json" || !file.Mode().IsRegular() || file.UncompressedSize64 > 64<<10 {
		return nil, ErrManifest
	}
	r, e := file.Open()
	if e != nil {
		return nil, ErrManifest
	}
	defer r.Close()
	raw, e := io.ReadAll(io.LimitReader(r, (64<<10)+1))
	if e != nil || len(raw) > 64<<10 {
		return nil, ErrManifest
	}
	var m struct {
		Version int      `json:"version"`
		Targets []Target `json:"targets"`
	}
	if strict(raw, &m) != nil || m.Version != 1 || len(assets) == 0 || len(assets) > 100 || len(m.Targets) != len(assets) {
		return nil, ErrManifest
	}
	remaining := make(map[string]bool, len(assets))
	for _, a := range assets {
		remaining[a] = true
	}
	workloads := map[[3]string]bool{}
	for _, t := range m.Targets {
		k := [3]string{t.Cluster, t.Namespace, t.Deployment}
		_, pinned := pinnedImage(t.Image)
		if !remaining[t.AssetID] || !validID(t.AssetID) || !label.MatchString(t.Cluster) || !label.MatchString(t.Namespace) || !validName(t.Deployment) || !label.MatchString(t.Container) || !pinned || workloads[k] {
			return nil, ErrManifest
		}
		delete(remaining, t.AssetID)
		workloads[k] = true
	}
	return m.Targets, nil
}
