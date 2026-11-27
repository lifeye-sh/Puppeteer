package projectwrapper

import (
	"strings"
	"testing"
)

func TestBoundedApplicationOutputRedactsCompleteLines(t *testing.T) {
	c := Config{Arguments: []string{"fixture-token"}, Environment: []string{"TOKEN=secret value"}}
	b := newOutputBuffer(c)
	_, _ = b.Write([]byte("hello fixture-"))
	if got := b.snapshot(); got.Text != "" {
		t.Fatal("incomplete line was exposed")
	}
	_, _ = b.Write([]byte("token secret+value\n"))
	got := b.snapshot()
	if got.Text != "hello [REDACTED] [REDACTED]\n" || got.Truncated || !got.Valid() {
		t.Fatal(got)
	}
	_, _ = b.Write([]byte(strings.Repeat("x", ringBytes+1024) + "discarded tail\nverified\n"))
	got = b.snapshot()
	if !got.Truncated || strings.Contains(got.Text, "discarded") || !strings.HasSuffix(got.Text, "verified\n") {
		t.Fatal("unbounded line exposed", got)
	}
}
