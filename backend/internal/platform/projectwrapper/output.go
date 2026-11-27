package projectwrapper

import (
	"bytes"
	"puppeteer/backend/internal/platform/projectlogs"
	"strings"
	"sync"
	"unicode/utf8"
)

const ringBytes = 32 << 10

type Output struct {
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

func (o Output) Valid() bool {
	return len(o.Text) <= projectlogs.MaxLogBytes && utf8.ValidString(o.Text) && strings.IndexFunc(o.Text, projectlogs.UnsafeRune) < 0
}

type outputBuffer struct {
	mu                sync.Mutex
	lines, pending    []byte
	dropped, oversize bool
	values            []string
}

func newOutputBuffer(c Config) *outputBuffer {
	values := append([]string{}, c.Arguments...)
	for _, item := range c.Environment {
		_, v, ok := strings.Cut(item, "=")
		if ok {
			values = append(values, v)
		}
	}
	// A multiline value can cross retained line boundaries. Mask its individual
	// lines as well, including when earlier lines have already been discarded.
	for _, v := range append([]string{}, values...) {
		if strings.ContainsAny(v, "\r\n") {
			values = append(values, strings.FieldsFunc(v, func(r rune) bool { return r == '\r' || r == '\n' })...)
		}
	}
	return &outputBuffer{values: values}
}
func (b *outputBuffer) Write(chunk []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(chunk)
	for len(chunk) > 0 {
		i := bytes.IndexByte(chunk, '\n')
		end := i + 1
		if i < 0 {
			end = len(chunk)
		}
		if !b.oversize {
			if len(b.pending)+end > ringBytes {
				b.pending = nil
				b.oversize = true
				b.dropped = true
			} else {
				b.pending = append(b.pending, chunk[:end]...)
			}
		}
		if i >= 0 {
			if !b.oversize {
				for len(b.lines)+len(b.pending) > ringBytes {
					idx := bytes.IndexByte(b.lines, '\n')
					b.lines = b.lines[idx+1:]
					b.dropped = true
				}
				b.lines = append(b.lines, b.pending...)
			}
			b.pending = nil
			b.oversize = false
		}
		chunk = chunk[end:]
	}
	return n, nil
}
func (b *outputBuffer) snapshot() Output {
	b.mu.Lock()
	whole := string(b.lines)
	dropped := b.dropped
	b.mu.Unlock()
	text, cut := projectlogs.Redact(whole, b.values)
	return Output{text, cut || dropped}
}
