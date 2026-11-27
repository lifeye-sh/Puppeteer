package projectrunner

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"strings"
	"testing"
)

func TestProbeFramingAndLocalCollection(t *testing.T) {
	r, _, _ := fixture()
	message := ProbeMessage{Type: ProbeStream, ConnectionEpoch: 7, Request: r}
	var b bytes.Buffer
	if err := WriteProbeFrame(&b, message); err != nil {
		t.Fatal(err)
	}
	raw, err := ReadProbeFrame(&b)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeProbeMessage(raw)
	if err != nil || decoded != message {
		t.Fatal(decoded, err)
	}
	for _, n := range []uint32{0, MaxMessageBytes + 1, 0xffffffff} {
		var header [4]byte
		binary.BigEndian.PutUint32(header[:], n)
		if _, err = ReadProbeFrame(bytes.NewReader(header[:])); err == nil {
			t.Fatal("unbounded frame accepted")
		}
	}
	for _, bad := range []string{string(raw) + `{}`, strings.Replace(string(raw), `"connectionEpoch":7`, `"connectionEpoch":7,"connectionEpoch":8`, 1), strings.Replace(string(raw), `"connectionEpoch":7`, `"connectionEpoch":0`, 1), strings.Replace(string(raw), `"type"`, `"Type"`, 1)} {
		if _, err = DecodeProbeMessage([]byte(bad)); err == nil {
			t.Fatal("ambiguous wrapper")
		}
	}
	if err = WriteProbeFrame(&b, strings.Repeat("x", MaxMessageBytes)); err == nil {
		t.Fatal("oversized write")
	}
	if _, err = ReadProbeFrame(bytes.NewReader([]byte{0, 0, 0, 2, '{'})); err != io.ErrUnexpectedEOF {
		t.Fatal("truncated frame", err)
	}
	e, err := CollectHost(context.Background())
	if !LocalPlatform().Known() {
		if err != ErrUnsupported {
			t.Fatal(err)
		}
		return
	}
	if err != nil || e.Platform != LocalPlatform() {
		t.Fatal(e, err)
	}
	if e.Platform.OS == "windows" && e.IISModulePresent == nil {
		t.Fatal("Windows evidence missing")
	}
	c, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = CollectHost(c); err == nil {
		t.Fatal("cancel ignored")
	}
}
