package projectlogs

import (
	"encoding/base64"
	"net/url"
	"sort"
	"strings"
	"unicode"
)

const MaxLogBytes = 4096

func UnsafeRune(r rune) bool { return !unicode.IsPrint(r) && r != '\n' && r != '\t' }

// Redact complete input before truncation, including common value encodings.
// It is not a defense against applications deliberately transforming secrets.
func Redact(text string, values []string) (string, bool) {
	needles := map[string]bool{}
	for _, v := range values {
		if v == "" {
			continue
		}
		for _, literal := range []string{v, strings.TrimSpace(v)} {
			if literal == "" {
				continue
			}
			for _, encoded := range []string{literal, url.QueryEscape(literal), url.PathEscape(literal), base64.StdEncoding.EncodeToString([]byte(literal)), base64.RawStdEncoding.EncodeToString([]byte(literal)), base64.URLEncoding.EncodeToString([]byte(literal))} {
				needles[encoded] = true
			}
		}
	}
	keys := make([]string, 0, len(needles))
	for v := range needles {
		keys = append(keys, v)
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i]) == len(keys[j]) {
			return keys[i] < keys[j]
		}
		return len(keys[i]) > len(keys[j])
	})
	pairs := make([]string, 0, 2*len(keys))
	for _, v := range keys {
		pairs = append(pairs, v, "[REDACTED]")
	}
	if len(pairs) > 0 {
		text = strings.NewReplacer(pairs...).Replace(text)
	}
	text = strings.ToValidUTF8(text, "")
	text = strings.Map(func(r rune) rune {
		if UnsafeRune(r) {
			return -1
		}
		return r
	}, text)
	truncated := len(text) > MaxLogBytes
	if truncated {
		text = strings.ToValidUTF8(text[len(text)-MaxLogBytes:], "")
	}
	return text, truncated
}
