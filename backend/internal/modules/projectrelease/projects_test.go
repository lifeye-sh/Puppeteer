package projectrelease

import (
	"strings"
	"testing"
)

func TestProjectInputValidation(t *testing.T) {
	for _, in := range []ProjectInput{
		{Slug: "api", Name: "订单服务"},
		{Slug: "a1", Name: strings.Repeat("中", 120), Description: strings.Repeat("中", 2000)},
	} {
		if err := ValidateProject(&in); err != nil {
			t.Fatal(err)
		}
	}
	for _, in := range []ProjectInput{
		{Slug: "a", Name: "one"}, {Slug: "API", Name: "upper"}, {Slug: "../api", Name: "path"},
		{Slug: "api", Name: " "}, {Slug: "api", Name: strings.Repeat("中", 121)},
		{Slug: "api", Name: "ok", Description: strings.Repeat("中", 2001)},
		{Slug: "api", Name: "nul\x00"}, {Slug: "api", Name: "bad", Description: string([]byte{0xff})},
	} {
		if ValidateProject(&in) == nil {
			t.Fatalf("accepted invalid input: %#v", in)
		}
	}
	in := ProjectInput{Slug: " api ", Name: " 项目 "}
	if err := ValidateProject(&in); err != nil || in.Name != "项目" || in.Slug != "api" {
		t.Fatal(in, err)
	}
}
