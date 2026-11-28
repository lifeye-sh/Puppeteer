// Package projectenvironment encodes bounded literal service environments.
// It never interpolates variables, invokes a shell or includes values in errors.
package projectenvironment

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxBytes = 64 << 10
const MaxVariables = 128

var ErrInvalid = errors.New("invalid service environment")
var namePattern = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,127}$`)

type Variable struct{ Name, Value string }

// Printable values deliberately exclude multiline/control syntax. Double quotes
// and backslashes use the common subset of Go and EnvironmentFile quoting.
func Encode(variables []Variable) ([]byte, error) {
	if len(variables) > MaxVariables {
		return nil, ErrInvalid
	}
	if len(variables) == 0 {
		return nil, nil
	}
	variables = append([]Variable{}, variables...)
	sort.Slice(variables, func(i, j int) bool { return variables[i].Name < variables[j].Name })
	var out bytes.Buffer
	previous := ""
	for _, v := range variables {
		if !namePattern.MatchString(v.Name) || v.Name == previous || len(v.Value) > 8192 || !utf8.ValidString(v.Value) || strings.IndexFunc(v.Value, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
			return nil, ErrInvalid
		}
		previous = v.Name
		out.WriteString(v.Name)
		out.WriteByte('=')
		out.WriteString(strconv.Quote(v.Value))
		out.WriteByte('\n')
		if out.Len() > MaxBytes {
			return nil, ErrInvalid
		}
	}
	return out.Bytes(), nil
}
func Decode(raw []byte) ([]Variable, error) {
	if len(raw) > MaxBytes || !utf8.Valid(raw) {
		return nil, ErrInvalid
	}
	if len(raw) == 0 {
		return []Variable{}, nil
	}
	lines := strings.Split(string(raw), "\n")
	if lines[len(lines)-1] != "" || len(lines) > MaxVariables+1 {
		return nil, ErrInvalid
	}
	out := []Variable{}
	for _, line := range lines[:len(lines)-1] {
		name, value, ok := strings.Cut(line, "=")
		if !ok {
			return nil, ErrInvalid
		}
		decoded, e := strconv.Unquote(value)
		if e != nil {
			return nil, ErrInvalid
		}
		out = append(out, Variable{Name: name, Value: decoded})
	}
	canonical, e := Encode(out)
	defer clear(canonical)
	if e != nil || !bytes.Equal(canonical, raw) {
		return nil, ErrInvalid
	}
	return out, nil
}

// Bind the digest to a unique execution so equal secrets across deployments do
// not produce a stable environment fingerprint. Values never enter receipts.
func Digest(requestID string, raw []byte) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}
	if _, e := Decode(raw); e != nil {
		return "", e
	}
	h := sha256.New()
	h.Write([]byte("nt-service-environment-v1\x00"))
	h.Write([]byte(requestID))
	h.Write([]byte{0})
	h.Write(raw)
	return hex.EncodeToString(h.Sum(nil)), nil
}
func Verify(requestID, digest string, size int64, raw []byte) error {
	if size < 0 || size > MaxBytes || int64(len(raw)) != size {
		return ErrInvalid
	}
	actual, e := Digest(requestID, raw)
	if e != nil || actual != digest {
		return ErrInvalid
	}
	return nil
}
