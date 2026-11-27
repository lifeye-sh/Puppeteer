package projectwindowsjob

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPreparationProtocolBindsBodyAndRedactsReceipt(t *testing.T) {
	s, q, data, jobs, store, driver := prepareFixture(t)
	q.Program.Environment = []string{"SECRET=" + strings.Repeat("x", 8000), "OTHER=" + strings.Repeat("y", 8000), "THIRD=" + strings.Repeat("z", 1000)}
	m, program, err := NewPreparationMessage(s, q, 7)
	if err != nil || len(program) <= 16<<10 {
		t.Fatal("large program body", err, len(program))
	}
	raw, _ := json.Marshal(m)
	if bytes.Contains(raw, []byte("SECRET")) || len(raw) > 16<<10 {
		t.Fatal("secret in control frame")
	}
	decoded, err := DecodePreparationMessage(raw)
	if err != nil {
		t.Fatal(err)
	}
	roundtrip, err := decoded.Request(s, program)
	if err != nil || !reflect.DeepEqual(q, roundtrip) {
		t.Fatal("body round trip", err)
	}
	prepared, err := prepare(context.Background(), s, q, data, jobs, store, driver, allow)
	if err != nil {
		t.Fatal(err)
	}
	status, err := inspectPreparation(context.Background(), s, q.Query(), jobs, store, allow)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := NewPreparedReceipt(s, q, prepared, status)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(receipt)
	for _, secret := range []string{"SECRET", s.PublicationRoot, s.Binding.ReaderSID, "app.exe"} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatal("receipt disclosed local configuration")
		}
	}
	if _, err = DecodePreparedReceipt(raw, s, q); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*PreparedReceipt){
		func(r *PreparedReceipt) { r.State = "succeeded" },
		func(r *PreparedReceipt) { r.RequestSHA256 = strings.Repeat("0", 64) },
		func(r *PreparedReceipt) { r.Binding.LeaseEpoch++ },
		func(r *PreparedReceipt) { r.FinishedAt = q.Files.Deadline },
		func(r *PreparedReceipt) { r.StartedAt = q.Files.IssuedAt.Add(-time.Second) },
		func(r *PreparedReceipt) { r.ConfigSHA256 = "invalid" },
	} {
		bad := receipt
		mutate(&bad)
		if bad.Validate(s, q) == nil {
			t.Fatal("accepted altered receipt")
		}
	}
}

func TestPreparationProtocolRejectsAmbiguityAndSubstitution(t *testing.T) {
	s, q, _, _, _, _ := prepareFixture(t)
	m, program, err := NewPreparationMessage(s, q, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range [][]byte{
		append(append([]byte{}, program...), ' '),
		bytes.Replace(program, []byte(`"maxProcesses":`), []byte(`"maxProcesses":1,"maxProcesses":`), 1),
		bytes.Replace(program, []byte(`"executable"`), []byte(`"Executable"`), 1),
		bytes.Replace(program, []byte(`"app.exe"`), []byte(`"other.exe"`), 1),
	} {
		bad := m
		hash := sha256.Sum256(body)
		bad.ProgramSHA256, bad.ProgramSize = hex.EncodeToString(hash[:]), int64(len(body))
		if _, err = bad.Request(s, body); err == nil {
			t.Fatal("accepted changed/noncanonical program")
		}
	}
	for _, mutate := range []func(*PreparationMessage){
		func(m *PreparationMessage) { m.ConnectionEpoch = 0 },
		func(m *PreparationMessage) { m.ProgramSize = MaxProgramBytes + 1 },
		func(m *PreparationMessage) { m.Files.Platform.OS = "linux" },
		func(m *PreparationMessage) { m.Type = "project-systemd.v1" },
		func(m *PreparationMessage) { m.ScopeSHA256 = strings.Repeat("A", 64) },
	} {
		bad := m
		mutate(&bad)
		if bad.Validate() == nil {
			t.Fatal("invalid header accepted")
		}
	}
	raw, _ := json.Marshal(m)
	for _, raw := range [][]byte{append(raw, raw...), bytes.Replace(raw, []byte(`"connectionEpoch":1`), []byte(`"connectionEpoch":1,"connectionEpoch":2`), 1), bytes.Replace(raw, []byte(`"type"`), []byte(`"Type"`), 1)} {
		if _, err = DecodePreparationMessage(raw); err == nil {
			t.Fatal("ambiguous header accepted")
		}
	}
}
