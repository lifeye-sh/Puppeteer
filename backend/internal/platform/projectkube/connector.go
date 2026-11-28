package projectkube

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type grant struct {
	ProjectID  string `json:"projectId"`
	UnitID     string `json:"unitId"`
	AssetID    string `json:"assetId"`
	Namespace  string `json:"namespace"`
	Deployment string `json:"deployment"`
	Container  string `json:"container"`
	UID        string `json:"uid"`
	Repository string `json:"repository"`
}
type cluster struct {
	Name      string  `json:"name"`
	Server    string  `json:"server"`
	CAFile    string  `json:"caFile"`
	TokenFile string  `json:"tokenFile"`
	Grants    []grant `json:"grants"`
}
type Connector struct {
	client   *http.Client
	token    string
	endpoint string
	target   Target
	approved grant
}

func readFile(path string, limit int64) ([]byte, error) {
	if !filepath.IsAbs(path) {
		return nil, ErrGrant
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, ErrGrant
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, ErrGrant
	}
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e != nil || int64(len(b)) > limit {
		return nil, ErrGrant
	}
	return b, nil
}

// Load rechecks the mounted operator grant and projected token on each request.
// Project users cannot supply an endpoint, credential, CA or workload UID.
func Load(path, project, unit string, target Target) (*Connector, error) {
	data, e := readFile(path, 512<<10)
	if e != nil {
		return nil, e
	}
	var config struct {
		Clusters []cluster `json:"clusters"`
	}
	if strict(data, &config) != nil || len(config.Clusters) > 100 {
		return nil, ErrGrant
	}
	var selected *cluster
	for i := range config.Clusters {
		c := &config.Clusters[i]
		if c.Name == target.Cluster {
			if selected != nil {
				return nil, ErrGrant
			}
			selected = c
		}
	}
	if selected == nil {
		return nil, ErrGrant
	}
	name, valid := pinnedImage(target.Image)
	if !valid {
		return nil, ErrManifest
	}
	var approved *grant
	for i := range selected.Grants {
		g := &selected.Grants[i]
		if g.ProjectID == project && g.UnitID == unit && g.AssetID == target.AssetID && g.Namespace == target.Namespace && g.Deployment == target.Deployment && g.Container == target.Container && g.Repository == name {
			if approved != nil || !validID(g.UID) {
				return nil, ErrGrant
			}
			approved = g
		}
	}
	if approved == nil {
		return nil, ErrGrant
	}
	u, e := url.Parse(selected.Server)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || u.RawPath != "" || (u.Path != "" && u.Path != "/") {
		return nil, ErrGrant
	}
	certs, e := readFile(selected.CAFile, 128<<10)
	if e != nil {
		return nil, e
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certs) {
		return nil, ErrGrant
	}
	raw, e := readFile(selected.TokenFile, 32<<10)
	if e != nil {
		return nil, e
	}
	token := strings.TrimSpace(string(raw))
	if token == "" || strings.ContainsAny(token, " \r\n\t") {
		return nil, ErrGrant
	}
	client := &http.Client{Timeout: 8 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	endpoint := "https://" + u.Host + "/apis/apps/v1/namespaces/" + target.Namespace + "/deployments/" + target.Deployment
	return &Connector{client: client, token: token, endpoint: endpoint, target: target, approved: *approved}, nil
}

const runKey = "release.next-terminal.io/run"

type metadata struct {
	Name        string            `json:"name"`
	Namespace   string            `json:"namespace"`
	UID         string            `json:"uid"`
	Version     string            `json:"resourceVersion"`
	Generation  int64             `json:"generation"`
	Deleting    *string           `json:"deletionTimestamp"`
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
}
type deployment struct {
	Kind string   `json:"kind"`
	API  string   `json:"apiVersion"`
	Meta metadata `json:"metadata"`
	Spec struct {
		Replicas *int `json:"replicas"`
		Paused   bool `json:"paused"`
		Template struct {
			Spec struct {
				Containers []struct {
					Name  string `json:"name"`
					Image string `json:"image"`
				} `json:"containers"`
			} `json:"spec"`
		} `json:"template"`
	} `json:"spec"`
	Status struct {
		Observed    int64 `json:"observedGeneration"`
		Replicas    int   `json:"replicas"`
		Updated     int   `json:"updatedReplicas"`
		Available   int   `json:"availableReplicas"`
		Unavailable int   `json:"unavailableReplicas"`
		Conditions  []struct {
			Type   string
			Status string
			Reason string
		} `json:"conditions"`
	} `json:"status"`
}
type Observation struct {
	UID         string
	Image       string
	Marker      string
	Ready       bool
	Failed      bool
	Version     string
	index       int
	annotations bool
}

func (c *Connector) call(ctx context.Context, method string, patch []byte) (Observation, error) {
	req, e := http.NewRequestWithContext(ctx, method, c.endpoint, bytes.NewReader(patch))
	if e != nil {
		return Observation{}, ErrCluster
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if patch != nil {
		req.Header.Set("Content-Type", "application/json-patch+json")
	}
	res, e := c.client.Do(req)
	if e != nil {
		return Observation{}, ErrCluster
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 200:
	case 401, 403:
		return Observation{}, ErrGrant
	case 404, 409, 422:
		return Observation{}, ErrOwnership
	default:
		return Observation{}, ErrCluster
	}
	raw, e := io.ReadAll(io.LimitReader(res.Body, (2<<20)+1))
	if e != nil || len(raw) > 2<<20 {
		return Observation{}, ErrCluster
	}
	var d deployment
	if json.Unmarshal(raw, &d) != nil || d.API != "apps/v1" || d.Kind != "Deployment" {
		return Observation{}, ErrCluster
	}
	m := d.Meta
	if m.UID != c.approved.UID || m.Name != c.target.Deployment || m.Namespace != c.target.Namespace || m.Labels["release.next-terminal.io/project"] != c.approved.ProjectID || m.Labels["release.next-terminal.io/unit"] != c.approved.UnitID || m.Deleting != nil || m.Version == "" || m.Generation < 1 || d.Spec.Paused {
		return Observation{}, ErrOwnership
	}
	observed := Observation{UID: m.UID, Version: m.Version, Marker: m.Annotations[runKey], annotations: m.Annotations != nil, index: -1}
	if observed.Marker != "" && !validID(observed.Marker) {
		return Observation{}, ErrOwnership
	}
	for i, container := range d.Spec.Template.Spec.Containers {
		if container.Name == c.target.Container {
			image, valid := pinnedImage(container.Image)
			if !valid || image != c.approved.Repository || observed.index >= 0 {
				return Observation{}, ErrOwnership
			}
			observed.Image = container.Image
			observed.index = i
		}
	}
	if observed.index < 0 {
		return Observation{}, ErrOwnership
	}
	desired := 1
	if d.Spec.Replicas != nil {
		desired = *d.Spec.Replicas
	}
	if d.Status.Observed >= m.Generation {
		observed.Ready = desired > 0 && d.Status.Replicas == desired && d.Status.Updated == desired && d.Status.Available == desired && d.Status.Unavailable == 0
		for _, condition := range d.Status.Conditions {
			if condition.Type == "Progressing" && condition.Status == "False" && condition.Reason == "ProgressDeadlineExceeded" {
				observed.Failed = true
			}
		}
	}
	return observed, nil
}
func (c *Connector) Observe(ctx context.Context) (Observation, error) {
	return c.call(ctx, http.MethodGet, nil)
}

// Change only the approved container image and our ownership marker, using the
// exact resourceVersion read to reject races with controllers or operators.
func (c *Connector) Change(ctx context.Context, from Observation, image, marker string) (Observation, error) {
	repo, valid := pinnedImage(image)
	if !valid || repo != c.approved.Repository || from.UID != c.approved.UID || from.index < 0 || !validID(marker) {
		return Observation{}, ErrOwnership
	}
	path := "/spec/template/spec/containers/" + strconv.Itoa(from.index)
	type op struct {
		Op    string `json:"op"`
		Path  string `json:"path"`
		Value any    `json:"value"`
	}
	ops := []op{{"test", "/metadata/uid", from.UID}, {"test", "/metadata/resourceVersion", from.Version}, {"test", path + "/name", c.target.Container}, {"test", path + "/image", from.Image}, {"replace", path + "/image", image}}
	if !from.annotations {
		ops = append(ops, op{"add", "/metadata/annotations", map[string]string{runKey: marker}})
	} else {
		ops = append(ops, op{"add", "/metadata/annotations/release.next-terminal.io~1run", marker})
	}
	raw, e := json.Marshal(ops)
	if e != nil {
		return Observation{}, e
	}
	after, e := c.call(ctx, http.MethodPatch, raw)
	if e == nil && (after.Image != image || after.Marker != marker) {
		return Observation{}, ErrOwnership
	}
	return after, e
}
