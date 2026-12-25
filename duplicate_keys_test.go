package setay

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func duplicatesOf(t *testing.T, err error) []DuplicateKey {
	t.Helper()
	var dup *DuplicateKeysError
	if !errors.As(err, &dup) {
		t.Fatalf("got %v, want a *DuplicateKeysError", err)
	}
	return dup.Keys
}

func same(path string, firstLine, line int) DuplicateKey {
	return DuplicateKey{Path: path, Line: line, FirstPath: path, FirstLine: firstLine}
}

// A key written twice is refused whatever the target is, by both ways of reading.
func TestDuplicateKeys(t *testing.T) {
	cases := []struct {
		name, src string
		want      []DuplicateKey
	}{
		{"top level", "{\n a = 7;\n a = 9;\n}", []DuplicateKey{same("a", 2, 3)}},
		{"same value", "{ a = 7; a = 7; }", []DuplicateKey{same("a", 1, 1)}},
		{"dicts are not merged", "{\n p = { deny = ['x']; };\n p = { allow = ['y']; };\n}", []DuplicateKey{same("p", 2, 3)}},
		{"three times", "{\n a = 1;\n a = 2;\n a = 3;\n}", []DuplicateKey{same("a", 2, 3), same("a", 2, 4)}},
		{"nested, in a list", "{\n s = [{ b = 1; }, {\n c = 1;\n c = 2; }];\n}", []DuplicateKey{same("s.1.c", 3, 4)}},
		{"all are reported", "{ a = { x = 1; x = 2; }; b = 1; b = 2; }", []DuplicateKey{same("a.x", 1, 1), same("b", 1, 1)}},
		{"inside a repeated dict", "{ a = 1; a = { x; x; }; }", []DuplicateKey{same("a", 1, 1), same("a.x", 1, 1)}},
		{"flag entry", "{ a; a = false; }", []DuplicateKey{same("a", 1, 1)}},
		{"quoting and escapes", `{ a = 1; 'a' = 2; "\x61" = 3; }`, []DuplicateKey{same("a", 1, 1), same("a", 1, 1)}},
		{"same variable", `{ "${SETAY_TEST_K}" = 1; "${SETAY_TEST_K}" = 2; }`,
			[]DuplicateKey{same(`"${SETAY_TEST_K}"`, 1, 1)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var m map[string]any
			if got := duplicatesOf(t, Unmarshal([]byte(c.src), &m)); !reflect.DeepEqual(got, c.want) {
				t.Errorf("Unmarshal into a map: got %+v, want %+v", got, c.want)
			}
			// No field matches, so this also covers keys the target ignores.
			var s struct{}
			if got := duplicatesOf(t, Unmarshal([]byte(c.src), &s)); !reflect.DeepEqual(got, c.want) {
				t.Errorf("Unmarshal into a struct: got %+v, want %+v", got, c.want)
			}
			_, err := ParseDocument(c.src)
			if got := duplicatesOf(t, err); !reflect.DeepEqual(got, c.want) {
				t.Errorf("ParseDocument: got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestNotDuplicateKeys(t *testing.T) {
	for _, src := range []string{
		"{}",
		"{ a = { x = 1; }; b = { x = 1; }; }",
		"{ a = [{ x = 1; }, { x = 1; }]; }",
		"{ a = 1; #{ a = 2; }#\n # a = 3;\n b = 'a = 4; a = 5;'; }",
		"{ a = 1; A = 2; }",
		"{ s = { 'x'=; 'x'=; }; }", // a set: nothing is lost
		`{ "${SETAY_TEST_K}" = 1; '${SETAY_TEST_K}' = 2; '"${SETAY_TEST_K}"' = 3; }`,
	} {
		var m map[string]any
		if err := Unmarshal([]byte(src), &m); err != nil {
			t.Errorf("Unmarshal(%s): %v", src, err)
		}
		if _, err := ParseDocument(src); err != nil {
			t.Errorf("ParseDocument(%s): %v", src, err)
		}
	}
}

// Different spellings can still mean the same field or map key. Only the target
// tells, so ParseDocument accepts these.
func TestDuplicateKeysByTarget(t *testing.T) {
	t.Setenv("SETAY_TEST_K", "a")
	type inner struct {
		Port int `setay:"port"`
	}
	cases := []struct {
		name, src string
		target    any
		want      DuplicateKey
	}{
		{"field in two cases", "{ v = {\n port = 1;\n Port = 2; }; }", new(struct{ V inner }),
			DuplicateKey{Path: "v.Port", Line: 3, FirstPath: "v.port", FirstLine: 2}},
		{"float key", "{ v = { '1' = 1; '1.0' = 2; }; }", new(struct{ V map[float64]int }),
			DuplicateKey{Path: "v.1.0", Line: 1, FirstPath: "v.1", FirstLine: 1}},
		{"variable", `{ v = { a = 1; "${SETAY_TEST_K}" = 2; }; }`, new(struct{ V map[string]int }), same("v.a", 1, 1)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			want := []DuplicateKey{c.want}
			if got := duplicatesOf(t, Unmarshal([]byte(c.src), c.target)); !reflect.DeepEqual(got, want) {
				t.Errorf("Unmarshal: got %+v, want %+v", got, want)
			}
			doc, err := ParseDocument(c.src)
			if err != nil {
				t.Fatal(err)
			}
			n, _ := doc.Field("v")
			duplicatesOf(t, n.Unmarshal(reflect.New(reflect.TypeOf(c.target).Elem().Field(0).Type).Interface()))
		})
	}
}

// Keys already in the target map are not duplicates; the document replaces them.
func TestUnmarshalOverExistingMapKeys(t *testing.T) {
	m := map[string]int{"a": 1, "b": 2}
	if err := Unmarshal([]byte("{ a = 3; }"), &m); err != nil || m["a"] != 3 || m["b"] != 2 {
		t.Errorf("got %v, %v", m, err)
	}
}

func TestDuplicateKeysMessage(t *testing.T) {
	var m map[string]any
	err := Unmarshal([]byte("{\n a = 1;\n a = 2;\n}"), &m)
	if want := `setay: duplicate key: "a" on line 3 was already given on line 2`; err == nil || err.Error() != want {
		t.Errorf("got %v, want %s", err, want)
	}
}

func TestEditCannotAddDuplicateKeys(t *testing.T) {
	doc, err := ParseDocument("{ a = 1; }")
	if err != nil {
		t.Fatal(err)
	}
	n, _ := doc.Field("a")
	cs := doc.Changes()
	if err := cs.SetRaw(n, "{ x = 1; x = 2; }"); err == nil {
		_, err = cs.Apply()
		duplicatesOf(t, err)
	} else {
		duplicatesOf(t, err)
	}
}

// Marshal does not write what Unmarshal would refuse.
func TestMarshalDuplicateKeys(t *testing.T) {
	type twice struct {
		A int `setay:"k,omitempty"`
		B int `setay:"k,omitempty"`
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, v := range []any{
		twice{A: 1, B: 2},
		map[any]int{1: 1, "1": 2},
		map[time.Time]int{now: 1, now.In(time.FixedZone("x", 3600)): 2},
	} {
		if out, err := Marshal(v); err == nil || !strings.Contains(err.Error(), "key") {
			t.Errorf("Marshal(%#v) = %s, %v; want an error", v, out, err)
		}
	}
	if _, err := Marshal(twice{A: 1}); err != nil {
		t.Errorf("only one of the fields is written: %v", err)
	}
}
