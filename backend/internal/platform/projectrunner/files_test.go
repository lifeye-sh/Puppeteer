package projectrunner

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestFileRequestScopeAndWire(t *testing.T) {
	probe, _, _ := fixture()
	probe.Binding.Protocol = FileProtocol
	q := FileRequest{Binding: probe.Binding, UnitID: probe.Binding.StepID, Operation: ApplyFiles, Platform: probe.Platform, ArtifactSHA256: strings.Repeat("b", 64), ArtifactSize: 512, ExpectedRevision: 2, IssuedAt: probe.IssuedAt, Deadline: probe.Deadline}
	sha, err := q.Digest()
	if err != nil {
		t.Fatal(err)
	}
	grant := FileGrant{Binding: q.Binding, UnitID: q.UnitID, RequestSHA256: sha, Platform: q.Platform, ExpiresAt: q.Deadline}
	if err = q.Authorize(q.IssuedAt, grant); err != nil {
		t.Fatal(err)
	}
	if err = q.Authorize(q.Deadline, grant); !errors.Is(err, ErrExpired) {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(q)
	if got, err := DecodeFileRequest(raw); err != nil || got != q {
		t.Fatal(got, err)
	}
	for _, bad := range []string{strings.Replace(string(raw), `"operation":`, `"Operation":`, 1), strings.Replace(string(raw), `"unitId":`, `"unitId":"11111111-1111-4111-8111-111111111111","unitId":`, 1), strings.Replace(string(raw), `"operation":`, `"shell":"whoami","operation":`, 1)} {
		if _, err = DecodeFileRequest([]byte(bad)); err == nil {
			t.Fatal("invalid wire accepted")
		}
	}
	for _, mutate := range []func(*FileRequest){
		func(v *FileRequest) { v.UnitID = v.Binding.RunID },
		func(v *FileRequest) { v.ArtifactSHA256 = strings.Repeat("c", 64) },
		func(v *FileRequest) { v.ExpectedRevision++ },
		func(v *FileRequest) { v.Binding.LeaseEpoch++ },
	} {
		bad := q
		mutate(&bad)
		if err = bad.Authorize(q.IssuedAt, grant); !errors.Is(err, ErrDenied) {
			t.Fatal(err)
		}
	}
	q.Deadline = q.IssuedAt.Add(MaxFileDuration + time.Second)
	if q.Validate() == nil {
		t.Fatal("unbounded lease")
	}
}
