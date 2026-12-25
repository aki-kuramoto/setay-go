package main

import (
	"strings"
	"testing"

	setay "github.com/aki-kuramoto/setay-go"
)

// setayq must read every escape as the library does, and what it writes must
// mean the same to the library.
func TestEscapes(t *testing.T) {
	var symbols strings.Builder
	for c := '!'; c <= '~'; c++ {
		if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z') {
			symbols.WriteString(`\` + string(c))
		}
	}
	for _, literal := range []string{
		`"x\$y"`, `'x\$y'`, `'x$y'`, `"\$\{HOME\}"`, `'${HOME}'`, `'{}'`, `'it\'s \\ "$1"'`,
		`"\n\r\t\0\x01\x1f\x7f\x41"`, `"\u3042\U0001F600\uD83D\uDE00"`, `'\u3042\U0001F600\uD83D\uDE00'`,
		`"` + symbols.String() + `"`, `'` + symbols.String() + `'`,
	} {
		src := "{ v = " + literal + "; k = { " + literal + " = 1; }; }"
		type doc struct {
			V string
			K map[string]int
		}
		var want doc
		if err := setay.Unmarshal([]byte(src), &want); err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		val, err := parseSetayToValue(src, false)
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		if got := val.dictVals["v"].strVal; got != want.V {
			t.Errorf("%s: read %q, want %q", literal, got, want.V)
		}
		for _, out := range []string{valueToSetayString(val), valueToSetayPretty(val, 0, "\t", false, false)} {
			var got doc
			if err := setay.Unmarshal([]byte(out), &got); err != nil {
				t.Errorf("%s: cannot read back %s: %v", literal, out, err)
			} else if _, ok := got.K[want.V]; !ok || got.V != want.V {
				t.Errorf("%s: written as %s, which reads as %+v", literal, out, got)
			}
		}
	}
}

func TestInvalidCodePoints(t *testing.T) {
	for _, src := range []string{
		`{ a = "\uD83D"; }`, `{ a = '\uDE00\uD83D'; }`, `{ a = "\U00110000"; }`, `{ a = "\U0000D83D"; }`,
		`{ a = "\UFFFFFFFF"; }`, `{ "\uD83D" = 1; }`, `{ s = { '\uD83D'=; }; }`,
	} {
		if v, err := parseSetayToValue(src, false); err == nil || !strings.Contains(err.Error(), "line 1") {
			t.Errorf("%s: got %v, %v; want an error", src, v, err)
		}
	}
}

// Unresolved references stay references, and literal text around them literal.
func TestUnresolvedReferencesAreKept(t *testing.T) {
	t.Setenv("SETAY_TEST_SET", "v$1")
	src := `{ a = "\$1 ${SETAY_TEST_UNSET} ${SETAY_TEST_SET}"; "k${SETAY_TEST_UNSET}" = '${SETAY_TEST_UNSET}'; s = { "e${SETAY_TEST_UNSET}"=; }; }`
	val, err := parseSetayToValue(src, true)
	if err != nil {
		t.Fatal(err)
	}
	want := `{ a = "\$1 ${SETAY_TEST_UNSET} v\$1"; "k${SETAY_TEST_UNSET}" = '${SETAY_TEST_UNSET}'; s = { "e${SETAY_TEST_UNSET}"=; } }`
	if got := valueToSetayString(val); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// How a string is quoted in the output must not affect its order.
func TestOrderDoesNotDependOnQuotes(t *testing.T) {
	src := `{ a = ['b', '$a', 'a', '{', '$a']; }`
	for filter, want := range map[string]string{
		".a | sort":                  `[ '$a', '$a', "a", "b", '{' ]`,
		".a | map([.]) | sort_by(.)": `[ [ '$a' ], [ '$a' ], [ "a" ], [ "b" ], [ '{' ] ]`,
		".a | unique":                `[ "b", '$a', "a", '{' ]`,
	} {
		if got := evalToStrings(t, filter, src); len(got) != 1 || got[0] != want {
			t.Errorf("%s: got %v, want %s", filter, got, want)
		}
	}
}

func TestUnresolvedReferencesInFilters(t *testing.T) {
	src := `{ a = ${SETAY_TEST_UNSET ?: 1}; b = ${ SETAY_TEST_UNSET ?: OTHER_UNSET ?: "x" }; c = "\$${SETAY_TEST_UNSET ?: 'y'}"; d = { "${SETAY_TEST_UNSET}" = 1; }; }`
	for filter, want := range map[string]string{
		"[.a, .b]":      `[ ${SETAY_TEST_UNSET ?: 1}, ${ SETAY_TEST_UNSET ?: OTHER_UNSET ?: "x" } ]`,
		`.c + "$!"`:     `"\$${SETAY_TEST_UNSET ?: 'y'}\$!"`,
		`"$" + .c`:      `"\$\$${SETAY_TEST_UNSET ?: 'y'}"`,
		`.c + .c`:       `"\$${SETAY_TEST_UNSET ?: 'y'}\$${SETAY_TEST_UNSET ?: 'y'}"`,
		`.d + {"x": 2}`: `{ "${SETAY_TEST_UNSET}" = 1; x = 2 }`,
	} {
		if got := evalToStrings(t, filter, src); len(got) != 1 || got[0] != want {
			t.Errorf("%s: got %v, want %s", filter, got, want)
		}
	}
}

func TestKeyQuoting(t *testing.T) {
	for _, key := range []string{"a-", "a", "_", "a-b", "a--", "-a", "1a", "", "é"} {
		out := valueToSetayString(&Value{kind: kindDict, dictKeys: []string{key}, dictVals: map[string]*Value{key: {kind: kindNull}}})
		var got map[string]any
		if err := setay.Unmarshal([]byte(out), &got); err != nil {
			t.Errorf("%q: cannot read back %s: %v", key, out, err)
		} else if _, ok := got[key]; !ok {
			t.Errorf("%q: %s reads as %v", key, out, got)
		}
	}
}

// Only --resolve-vars replaces references.
func TestResolveVars(t *testing.T) {
	t.Setenv("SETAY_TEST_SET", "v$1")
	src := `{ a = ${SETAY_TEST_SET}; b = "<${SETAY_TEST_SET}>"; "k${SETAY_TEST_SET}" = 1; s = { ${SETAY_TEST_SET}=; }; c = ${SETAY_TEST_UNSET ?: SETAY_TEST_SET}; d = ${SETAY_TEST_UNSET ?: 7}; e = "<${SETAY_TEST_UNSET ?: 'x'}>"; f = ${SETAY_TEST_UNSET}; t = UtcTs("${SETAY_TEST_UNSET ?: '2026-01-02T03:04:05Z'}") }`
	for resolve, want := range map[bool]string{
		false: src,
		true:  `{ a = 'v$1'; b = '<v$1>'; 'kv$1' = 1; s = { 'v$1'=; }; c = 'v$1'; d = "7"; e = "<x>"; f = ${SETAY_TEST_UNSET}; t = UtcTs("2026-01-02T03:04:05Z") }`,
	} {
		val, err := parseSetayToValue(src, resolve)
		if err != nil {
			t.Fatal(err)
		}
		if got := valueToSetayString(val); got != want {
			t.Errorf("resolve %v:\n got %s\nwant %s", resolve, got, want)
		}
	}
}
