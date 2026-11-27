package projectenvironment

import (
	"bytes"
	"strings"
	"testing"
)

func TestLiteralEnvironment(t *testing.T) {
	input := []Variable{{Name: "Z", Value: " leading trailing "}, {Name: "A", Value: "中文 $HOME %n \\\"' = # ; `"}}
	raw, e := Encode(input)
	if e != nil {
		t.Fatal(e)
	}
	got, e := Decode(raw)
	if e != nil || len(got) != 2 || got[0] != input[1] || got[1] != input[0] {
		t.Fatal("literal round trip failed", e)
	}
	first, _ := Digest("request-one", raw)
	second, _ := Digest("request-two", raw)
	if first == second || Verify("request-one", first, int64(len(raw)), raw) != nil {
		t.Fatal("binding")
	}
	if Verify("request-two", first, int64(len(raw)), raw) == nil {
		t.Fatal("cross-request environment accepted")
	}
	for _, values := range [][]Variable{{{Name: "A", Value: "x\nB=evil"}}, {{Name: "A", Value: "\u2028"}}, {{Name: "A", Value: strings.Repeat("x", 8193)}}, {{Name: "A", Value: "first"}, {Name: "A", Value: "second"}}, {{Name: "A-B", Value: "bad"}}} {
		if _, e := Encode(values); e == nil {
			t.Fatal("invalid input accepted")
		}
	}
	for _, value := range [][]byte{[]byte("A=x\n"), []byte("A=\"x\"\n# comment\n"), []byte("B=\"x\"\nA=\"x\"\n"), bytes.Repeat([]byte("x"), MaxBytes+1)} {
		if _, e := Decode(value); e == nil {
			t.Fatal("noncanonical input accepted")
		}
	}
}
