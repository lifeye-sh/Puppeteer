package projectservicejob

import (
	"encoding/base64"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestServiceLogsRedactBeforeTruncation(t *testing.T) {
	secret := "synthetic-$%\"-secret"
	text := "visible " + secret + " " + url.QueryEscape(secret) + " " + base64.StdEncoding.EncodeToString([]byte(secret)) + "\x1b[31m\u202e"
	result, cut := redactLog(text, []string{secret, secret[:9]})
	if cut || strings.Contains(result, secret) || strings.Contains(result, url.QueryEscape(secret)) || strings.Contains(result, base64.StdEncoding.EncodeToString([]byte(secret))) || strings.ContainsAny(result, "\x1b\u202e") || strings.Count(result, "[REDACTED]") != 3 {
		t.Fatal("unsafe log output")
	}
	text = strings.Repeat("前", MaxLogBytes) + secret
	result, cut = redactLog(text, []string{secret})
	if !cut || len(result) > MaxLogBytes || !utf8.ValidString(result) || !strings.HasSuffix(result, "[REDACTED]") {
		t.Fatal("truncation")
	}
	// A secret straddling the output boundary must never leave a visible suffix.
	result, _ = redactLog(strings.Repeat("x", MaxLogBytes)+secret+strings.Repeat("y", MaxLogBytes-2), []string{secret})
	if strings.Contains(result, "secret") {
		t.Fatal("boundary leak")
	}
	result, _ = redactLog("line "+secret, []string{" " + secret + " "})
	if strings.Contains(result, secret) {
		t.Fatal("journal whitespace normalization leaked value")
	}
}
