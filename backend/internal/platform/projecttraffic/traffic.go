// Package projecttraffic implements the single-listener blue/green connector protocol.
package projecttraffic

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"time"
)

const Lease = 15 * time.Second
const Window = 60 * time.Second

var ValidID = regexp.MustCompile("^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$").MatchString
var digest = regexp.MustCompile("^[0-9a-f]{64}$").MatchString
var ErrConfiguration = errors.New("invalid traffic route configuration")

type Binding struct {
	ID          string `json:"id"`
	Project     string `json:"projectId"`
	Plan        string `json:"planId"`
	Snapshot    string `json:"snapshotSha256"`
	Blue        string `json:"blueAssetId"`
	Green       string `json:"greenAssetId"`
	TokenDigest string `json:"tokenSha256"`
	Policy      Policy `json:"policy"`
}
type Policy struct {
	MinRequests     int `json:"minRequests"`
	MaxErrorPercent int `json:"maxErrorPercent"`
	MaxLatencyMS    int `json:"maxLatencyMs"`
	ObserveSeconds  int `json:"observeSeconds"`
}

func (p Policy) Valid() bool {
	return p.MinRequests >= 1 && p.MinRequests <= 1000000 && p.MaxErrorPercent >= 0 && p.MaxErrorPercent < 100 && p.MaxLatencyMS > 0 && p.MaxLatencyMS <= 60000 && p.ObserveSeconds >= 5 && p.ObserveSeconds <= 3600
}
func (b Binding) Valid() bool {
	return ValidID(b.ID) && ValidID(b.Project) && ValidID(b.Plan) && ValidID(b.Blue) && ValidID(b.Green) && b.Blue != b.Green && digest(b.Snapshot) && digest(b.TokenDigest) && b.Policy.Valid()
}
func Bindings(path string) ([]Binding, error) {
	if path == "" {
		return []Binding{}, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []Binding
	if len(data) > 256*1024 || json.Unmarshal(data, &out) != nil || len(out) > 512 {
		return nil, ErrConfiguration
	}
	ids := map[string]bool{}
	secrets := map[string]bool{}
	for _, b := range out {
		if !b.Valid() || ids[b.ID] || secrets[b.TokenDigest] {
			return nil, ErrConfiguration
		}
		ids[b.ID] = true
		secrets[b.TokenDigest] = true
	}
	return out, nil
}
func (b Binding) Digest() string {
	// Token rotations do not change the route identity.
	b.TokenDigest = ""
	data, _ := json.Marshal(b)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
func (b Binding) Auth(token string) bool {
	sum := sha256.Sum256([]byte(token))
	return len(token) >= 32 && subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(b.TokenDigest)) == 1
}

type Report struct {
	Instance      string `json:"instance"`
	Sequence      int64  `json:"sequence"`
	Version       int64  `json:"version"`
	Weight        int    `json:"weight"`
	Blue          bool   `json:"blueHealthy"`
	Green         bool   `json:"greenHealthy"`
	GreenRequests int64  `json:"greenRequests"`
	GreenErrors   int64  `json:"greenErrors"`
	MaxLatencyMS  int64  `json:"maxLatencyMs"`
}

func (r Report) Valid() bool {
	return ValidID(r.Instance) && r.Sequence > 0 && r.Version >= 0 && r.Weight >= 0 && r.Weight <= 100 && r.GreenRequests >= 0 && r.GreenRequests <= 1e12 && r.GreenErrors >= 0 && r.GreenErrors <= r.GreenRequests && r.MaxLatencyMS >= 0
}
func (p Policy) Failure(r Report) string {
	if !r.Green {
		return "green_probe"
	}
	if r.GreenRequests >= int64(p.MinRequests) {
		if r.GreenErrors*100 > r.GreenRequests*int64(p.MaxErrorPercent) {
			return "error_rate"
		}
		if r.MaxLatencyMS > int64(p.MaxLatencyMS) {
			return "latency"
		}
	}
	return ""
}
func (p Policy) Gate(r Report, elapsed time.Duration) bool {
	return r.Blue && p.Failure(r) == "" && elapsed >= time.Second*time.Duration(p.ObserveSeconds) && (r.Weight == 0 || r.GreenRequests >= int64(p.MinRequests))
}

type Command struct {
	Version int64 `json:"version"`
	Weight  int   `json:"weight"`
}
