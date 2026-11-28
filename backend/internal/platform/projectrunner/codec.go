package projectrunner

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"
)

// Check exact field spelling and duplicates before decoding. encoding/json's
// default case-insensitive field matching and last-key-wins are not wire rules.
func checkValue(d *json.Decoder, t reflect.Type) error {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	token, err := d.Token()
	if err != nil {
		return ErrInvalid
	}
	if token == nil {
		return ErrInvalid
	}
	if t == reflect.TypeOf(time.Time{}) {
		if _, ok := token.(string); !ok {
			return ErrInvalid
		}
		return nil
	}
	// encoding/json represents []byte as a standard padded base64 string.
	// Reject alternative spellings and arrays for this specific wire type.
	if t == reflect.TypeOf([]byte(nil)) {
		s, ok := token.(string)
		if !ok {
			return ErrInvalid
		}
		data, err := base64.StdEncoding.Strict().DecodeString(s)
		if err != nil || base64.StdEncoding.EncodeToString(data) != s {
			return ErrInvalid
		}
		return nil
	}
	if t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
		if token != json.Delim('[') {
			return ErrInvalid
		}
		count := 0
		for d.More() {
			if err := checkValue(d, t.Elem()); err != nil {
				return err
			}
			count++
		}
		if end, err := d.Token(); err != nil || end != json.Delim(']') {
			return ErrInvalid
		}
		if t.Kind() == reflect.Array && count != t.Len() {
			return ErrInvalid
		}
		return nil
	}
	if t.Kind() != reflect.Struct {
		if _, ok := token.(json.Delim); ok {
			return ErrInvalid
		}
		return nil // json.Unmarshal checks the primitive's exact type and bounds.
	}
	if token != json.Delim('{') {
		return ErrInvalid
	}
	fields := make(map[string]reflect.Type, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name := strings.Split(f.Tag.Get("json"), ",")[0]
		if name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		fields[name] = f.Type
	}
	seen := map[string]bool{}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return ErrInvalid
		}
		name, ok := key.(string)
		field, exists := fields[name]
		if !ok || !exists || seen[name] {
			return ErrInvalid
		}
		seen[name] = true
		if err := checkValue(d, field); err != nil {
			return err
		}
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') {
		return ErrInvalid
	}
	return nil
}

func decode(raw []byte, out any) error {
	if len(raw) == 0 || len(raw) > MaxMessageBytes || !utf8.Valid(raw) {
		return ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := checkValue(d, reflect.TypeOf(out).Elem()); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return ErrInvalid
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return ErrInvalid
	}
	return nil
}

// DecodeBounded shares the protocol's size, UTF-8, duplicate-key and exact-field
// checks with extension messages. Semantic validation remains the caller's job.
func DecodeBounded(raw []byte, out any) error {
	v := reflect.ValueOf(out)
	if !v.IsValid() || v.Kind() != reflect.Pointer || v.IsNil() {
		return ErrInvalid
	}
	return decode(raw, out)
}

// DecodeRequest only validates the message. Authorize is separately mandatory.
func DecodeRequest(raw []byte) (Request, error) {
	var r Request
	if err := decode(raw, &r); err != nil {
		return Request{}, err
	}
	if err := r.Validate(); err != nil {
		return Request{}, err
	}
	return r, nil
}

func DecodeReceipt(raw []byte, request Request) (Receipt, error) {
	var r Receipt
	if err := decode(raw, &r); err != nil {
		return Receipt{}, err
	}
	if err := r.Validate(request); err != nil {
		return Receipt{}, err
	}
	return r, nil
}
