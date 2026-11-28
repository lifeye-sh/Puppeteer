package projectrunner

import (
	"encoding/binary"
	"encoding/json"
	"io"
)

const ProbeStream = "project-probe.v1"

// ConnectionEpoch fences a specific authenticated Agent connection, independently
// of the immutable per-attempt lease epoch inside Request.Binding.
type ProbeMessage struct {
	Type            string  `json:"type"`
	ConnectionEpoch int64   `json:"connectionEpoch"`
	Request         Request `json:"request"`
}

func DecodeProbeMessage(raw []byte) (ProbeMessage, error) {
	var v ProbeMessage
	if err := decode(raw, &v); err != nil {
		return ProbeMessage{}, err
	}
	if v.Type != ProbeStream || v.ConnectionEpoch <= 0 {
		return ProbeMessage{}, ErrInvalid
	}
	if err := v.Request.Validate(); err != nil {
		return ProbeMessage{}, err
	}
	return v, nil
}

// ReadProbeFrame bounds the advertised size before allocating payload bytes.
func ReadProbeFrame(r io.Reader) ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(header[:])
	if n == 0 || n > MaxMessageBytes {
		return nil, ErrInvalid
	}
	raw := make([]byte, int(n))
	_, err := io.ReadFull(r, raw)
	return raw, err
}
func WriteProbeFrame(w io.Writer, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return ErrInvalid
	}
	if len(raw) == 0 || len(raw) > MaxMessageBytes {
		return ErrInvalid
	}
	var h [4]byte
	binary.BigEndian.PutUint32(h[:], uint32(len(raw)))
	for _, b := range [][]byte{h[:], raw} {
		for len(b) > 0 {
			n, e := w.Write(b)
			if n < 0 || n > len(b) || n == 0 && e == nil {
				return io.ErrShortWrite
			}
			if e != nil {
				return e
			}
			b = b[n:]
		}
	}
	return nil
}
