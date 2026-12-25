package main

import (
	"errors"
	"reflect"
	"testing"

	setay "github.com/aki-kuramoto/setay-go"
)

func TestDuplicateKeysAreRefused(t *testing.T) {
	t.Setenv("SETAY_TEST_K", "a")
	cases := []struct {
		src  string
		want []setay.DuplicateKey
	}{
		{"{\n a = 1;\n 'a' = 2;\n}", []setay.DuplicateKey{{Path: "a", Line: 3, FirstPath: "a", FirstLine: 2}}},
		{"{ a; a = 1;\n a = 2; }", []setay.DuplicateKey{
			{Path: "a", Line: 1, FirstPath: "a", FirstLine: 1}, {Path: "a", Line: 2, FirstPath: "a", FirstLine: 1}}},
		{"{ s = [{ b = 1; }, {\n c = 1;\n c = 2; }]; }", []setay.DuplicateKey{{Path: "s.1.c", Line: 3, FirstPath: "s.1.c", FirstLine: 2}}},
		{`{ p = { a = 1; "${SETAY_TEST_K}" = 2; }; }`, []setay.DuplicateKey{{Path: "p.a", Line: 1, FirstPath: "p.a", FirstLine: 1}}},
	}
	for _, c := range cases {
		_, err := parseSetayToValue(c.src, true)
		var dup *setay.DuplicateKeysError
		if !errors.As(err, &dup) || !reflect.DeepEqual(dup.Keys, c.want) {
			t.Errorf("%s: got %v, want %+v", c.src, err, c.want)
		}
	}
}

func TestRepeatsThatAreNotDuplicateKeys(t *testing.T) {
	for _, src := range []string{
		"{ a = { x = 1; }; b = { x = 1; }; }",
		"{ a = [{ x = 1; }, { x = 1; }]; A = 2; }",
		"{ s = { 'x'=; 'x'=; }; }",
		`{ "\u3042" = 1; "\u3044" = 2; "\uD83D\uDE00" = 3; "\uD83D\uDE01" = 4; }`,
	} {
		if _, err := parseSetayToValue(src, false); err != nil {
			t.Errorf("%s: %v", src, err)
		}
	}
}

func TestSurrogatePairs(t *testing.T) {
	for _, src := range []string{`{ a = "x\uD83D\uDE00y"; }`, `{ a = 'x\uD83D\uDE00y'; }`} {
		v, err := parseSetayToValue(src, false)
		if err != nil {
			t.Fatal(err)
		}
		if got := v.dictVals["a"].strVal; got != "x\U0001F600y" {
			t.Errorf("%s: got %q", src, got)
		}
	}
}
