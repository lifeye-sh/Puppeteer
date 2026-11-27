package projectrelease

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
)

func TestVersionManifestCanonicalDigest(t *testing.T) {
	a := VersionManifestItem{ComponentID: "00000000-0000-0000-0000-000000000001", TargetOS: "linux", TargetArch: "amd64", ArtifactID: "00000000-0000-0000-0000-000000000002", SHA256: strings.Repeat("a", 64)}
	b := a
	b.TargetOS = "windows"
	b.ArtifactID = "00000000-0000-0000-0000-000000000003"
	manifest, digest, err := versionManifest([]VersionManifestItem{b, a})
	if err != nil {
		t.Fatal(err)
	}
	_, reordered, _ := versionManifest([]VersionManifestItem{a, b})
	if digest != reordered {
		t.Fatal("selection order changes digest")
	}
	raw, _ := json.Marshal(manifest)
	expected := `{"version":1,"items":[{"componentId":"00000000-0000-0000-0000-000000000001","targetOS":"linux","targetArch":"amd64","artifactId":"00000000-0000-0000-0000-000000000002","sha256":"` + strings.Repeat("a", 64) + `"},{"componentId":"00000000-0000-0000-0000-000000000001","targetOS":"windows","targetArch":"amd64","artifactId":"00000000-0000-0000-0000-000000000003","sha256":"` + strings.Repeat("a", 64) + `"}]}`
	sum := sha256.Sum256([]byte(expected))
	if string(raw) != expected || digest != hex.EncodeToString(sum[:]) {
		t.Fatal(string(raw), digest)
	}
	b.SHA256 = strings.Repeat("b", 64)
	_, changed, _ := versionManifest([]VersionManifestItem{a, b})
	if changed == digest {
		t.Fatal("digest did not bind artifact hash")
	}
	b = a
	b.ArtifactID = "00000000-0000-0000-0000-000000000004"
	_, changed, _ = versionManifest([]VersionManifestItem{b})
	_, single, _ := versionManifest([]VersionManifestItem{a})
	if changed == single {
		t.Fatal("digest did not bind artifact id")
	}
}
func TestReleaseVersionInputLimits(t *testing.T) {
	good := func() ReleaseVersionInput {
		return ReleaseVersionInput{Name: "1.0.0", Items: []VersionArtifactInput{{ArtifactID: "00000000-0000-0000-0000-000000000001", SHA256: strings.Repeat("a", 64)}}}
	}
	for _, mutate := range []func(*ReleaseVersionInput){func(v *ReleaseVersionInput) { v.Items = nil }, func(v *ReleaseVersionInput) { v.Items = append(v.Items, v.Items[0]) }, func(v *ReleaseVersionInput) { v.Name = "../bad" }, func(v *ReleaseVersionInput) { v.Description = strings.Repeat("中", 2001) }, func(v *ReleaseVersionInput) { v.Items[0].SHA256 = "bad" }, func(v *ReleaseVersionInput) { v.Items = make([]VersionArtifactInput, 33) }} {
		in := good()
		mutate(&in)
		if ValidateReleaseVersion(&in) == nil {
			t.Fatalf("accepted %+v", in)
		}
	}
	in := good()
	in.Description = strings.Repeat("中", 2000)
	if err := ValidateReleaseVersion(&in); err != nil {
		t.Fatal(err)
	}
}
