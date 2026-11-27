package projectwrapper

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectpublish"
	"strings"
	"testing"
)

func configFixture() Config {
	hash := func(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }
	in := projectfiles.Input{AttemptID: "3de781dd-54c8-4053-9c39-9eeb05170b40", ArtifactSHA256: hash([]byte("zip"))}
	m := projectfiles.Manifest{Version: 1, Input: in, Entries: []projectfiles.Entry{{Path: "app.exe", Size: 4, Mode: 0700, SHA256: hash([]byte("code"))}}}
	raw, _ := json.Marshal(m)
	source := projectfiles.Receipt{Input: in, ManifestSHA256: hash(raw), ExpandedSize: 4, FileCount: 1, EntryCount: 1}
	b := projectpublish.WindowsBinding{Owner: projectfiles.ReleaseOwner{ProjectID: "7143acdf-0edb-44be-a70a-f316e67919d4", UnitID: "2759c6a6-8eec-4a42-b33b-d8a5e193f799"}, ReaderSID: "S-1-5-80-1-2-3-4-5"}
	return Config{Version: 1, Binding: b, Name: "test", Publication: projectpublish.WindowsReceipt{Binding: b, Source: source, ManifestSHA256: hash([]byte("publication"))}, Files: m, Executable: "app.exe", WorkingDirectory: ".", Arguments: []string{}, Environment: []string{}, MaxProcesses: 8}
}
func TestWrapperConfigurationBinding(t *testing.T) {
	c := configFixture()
	raw, digest, e := c.Encode()
	if e != nil {
		t.Fatal(e)
	}
	decoded, e := Decode(raw, digest)
	if e != nil || decoded.ServiceName() != c.ServiceName() {
		t.Fatal(e)
	}
	if _, e = Decode(append(raw, ' '), digest); e == nil {
		t.Fatal("digest bypass")
	}
	for _, mutate := range []func(*Config){func(c *Config) { c.Version = 2 }, func(c *Config) { c.Executable = "../app.exe" }, func(c *Config) { c.Executable = "missing.exe" }, func(c *Config) { c.WorkingDirectory = "absent" }, func(c *Config) { c.Binding.ReaderSID = "S-1-5-19" }, func(c *Config) { c.Publication.Source.FileCount = 2 }, func(c *Config) { c.Files.Entries[0].SHA256 = strings.Repeat("0", 64) }, func(c *Config) { c.Environment = []string{"Path=a", "PATH=b"} }, func(c *Config) { c.Arguments = []string{"bad\x00"} }, func(c *Config) { c.MaxProcesses = 129 }} {
		changed := configFixture()
		mutate(&changed)
		if changed.Validate() == nil {
			t.Fatal("invalid configuration accepted", changed)
		}
	}
	for _, raw := range [][]byte{append([]byte(" "), raw...), []byte(strings.Replace(string(raw), `"version":1`, `"version":1,"version":1`, 1))} {
		sum := sha256.Sum256(raw)
		if _, e = Decode(raw, hex.EncodeToString(sum[:])); e == nil {
			t.Fatal("noncanonical configuration accepted")
		}
	}
}
