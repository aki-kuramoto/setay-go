package main

import (
	"reflect"
	"strings"
	"testing"

	setay "github.com/aki-kuramoto/setay-go"
)

// What setayq writes must be the same value to the library as what it read.
func TestNumbersAndSetsKeepTheirValue(t *testing.T) {
	for _, literal := range []string{
		"0", "-0", "007", "-42", "0x10", "-0XfF", "0b101", "0o17", "0d09",
		"9007199254740993", "9223372036854775807", "-9223372036854775808", "18446744073709551615", "0xFFFFFFFFFFFFFFFF",
		"1.5", "-2.5e-3", "1e300", "0.1", "1.0", "-3.0", "1e3", "0.0", "1e14", "1e15", "1234567890123456.0", "[1, 1.0]",
		"{=;}", "{ 'x'=; }", "{ 'x'=; 'a b'=; 'null'=; '7'=; }", "{ 7=; 0x10=; 9007199254740993=; 1.5=; }",
		"{ null=; true=; false=; }", `{ UtcTs("2026-01-02T03:04:05Z")=; }`, "[{=;}, { 1=; }, []]",
	} {
		src := "{ v = " + literal + "; }"
		var want map[string]any
		if err := setay.Unmarshal([]byte(src), &want); err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		val, err := parseSetayToValue(src, false)
		if err != nil {
			t.Errorf("%s: %v", src, err)
			continue
		}
		for _, out := range []string{valueToSetayString(val), valueToSetayPretty(val, 0, "\t", false, false)} {
			var got map[string]any
			if err := setay.Unmarshal([]byte(out), &got); err != nil {
				t.Errorf("%s: cannot read back %s: %v", literal, out, err)
			} else if !reflect.DeepEqual(got, want) {
				t.Errorf("%s: written as %s, which reads as %#v, want %#v", literal, out, got, want)
			}
		}
	}
}

func TestNumberFilters(t *testing.T) {
	src := `{ big = 9007199254740993; near = 9007199254740992; hex = 0x10; f = 16.0; l = [9007199254740993, 9007199254740992, 16, 0x10, 16.0, 1e15, 1000000000000000]; }`
	for filter, want := range map[string]string{
		".big":                                 "9007199254740993",
		".big + 1":                             "9007199254740994",
		".big - .near":                         "1",
		".big == .near":                        "false",
		".big > .near":                         "true",
		".hex == .f":                           "true",
		".f + 0.5":                             "16.5",
		".l | unique | length":                 "4",
		".l | sort | .[0]":                     "16",
		`"9007199254740993" | tonumber`:        "9007199254740993",
		`"[9007199254740993, 1.5]" | fromjson`: "[ 9007199254740993, 1.5 ]",
		"9007199254740993":                     "9007199254740993",
		"[range(3)]":                           "[ 0, 1, 2 ]",
		"[range(0; 1; 0.5)]":                   "[ 0.0, 0.5 ]",
		".f, .f + 1":                           "16.0 17.0",
	} {
		if got := strings.Join(evalToStrings(t, filter, src), " "); got != want {
			t.Errorf("%s: got %s, want %s", filter, got, want)
		}
	}
}

func TestSetFilters(t *testing.T) {
	src := `{ s = { 'x'=; 7=; '8'=; }; }`
	for filter, want := range map[string]string{
		".s[]":                  `"x" 7 "8"`,
		".s | keys":             `[ 7, "8", "x" ]`,
		".s | length":           "3",
		".s.x, .s.y":            "true false",
		`.s | has("x")`:         "true",
		".s | (has(7), has(9))": "true false",
	} {
		if got := strings.Join(evalToStrings(t, filter, src), " "); got != want {
			t.Errorf("%s: got %s, want %s", filter, got, want)
		}
	}
}

func TestNumbersAndSetsToJSON(t *testing.T) {
	val, err := parseSetayToValue(`{ n = 9007199254740993; h = 0x10; s = { 'x'=; 7=; null=; }; }`, false)
	if err != nil {
		t.Fatal(err)
	}
	for want, opts := range map[string]outputOptions{
		`{"n":9007199254740993,"h":16,"s":["x",7,null]}`:                    {compact: true},
		`{"n":9007199254740993,"h":16,"s":{"x":true,"7":true,"null":true}}`: {compact: true, setAsObject: true},
		`{"h":16,"n":9007199254740993,"s":{"7":true,"null":true,"x":true}}`: {compact: true, setAsObject: true, sortKeys: true},
	} {
		if got, err := valueToJSON(val, opts); err != nil || string(got) != want {
			t.Errorf("got %s, %v, want %s", got, err, want)
		}
	}
	back, err := jsonToValue(`{"n": 9007199254740993, "f": 0.5, "z": null, "l": [1]}`)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := valueToSetayString(back), "{ f = 0.5; l = [ 1 ]; n = 9007199254740993; z = null }"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	for _, bad := range []string{"1 2", "{", "1e999", ""} {
		if _, err := jsonToValue(bad); err == nil {
			t.Errorf("%q is accepted", bad)
		}
	}
}

func TestNumberErrors(t *testing.T) {
	if _, err := parseSetayToValue("{\n a = 1e999; }", false); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("got %v, want an out of range error", err)
	}
}

func TestArithmetic(t *testing.T) {
	for _, c := range [][4]string{
		{"9007199254740993", "*", "2", "18014398509481986"},
		{"16", "/", "4", "4"}, {"16", "/", "5", "3.2"}, {"-7", "%", "3", "-1"}, {"7.5", "%", "2", "1.0"},
		{"1", "/", "0", ""}, {"1", "%", "0", ""}, {"1.5", "/", "0", ""}, {"1.5", "%", "0.5", ""},
	} {
		l, errL := decimalValue(c[0])
		r, errR := decimalValue(c[2])
		if errL != nil || errR != nil {
			t.Fatal(errL, errR)
		}
		v, err := arithmetic(c[1], l, r)
		if c[3] == "" {
			if err == nil {
				t.Errorf("%v: want an error", c)
			}
		} else if err != nil || formatNumber(v) != c[3] {
			t.Errorf("%v: got %v, %v", c, v, err)
		}
	}
}

func TestEquality(t *testing.T) {
	src := `{
		s1 = { 'x'=; 7=; }; s2 = { 0x7=; 'x'=; 'x'=; }; s3 = { 'x'=; '7'=; }; empty = {=;};
		t1 = UtcTs('2026-01-02 03:04:05'); t2 = UtcTs("2026-01-02T12:04:05+09:00"); t3 = UtcTs("2026-01-02T03:04:05.5Z");
		bad1 = UtcTs("${SETAY_TEST_UNSET}"); bad2 = UtcTs("${SETAY_TEST_UNSET}Z");
		v1 = ${SETAY_TEST_UNSET ?: 1}; v2 = ${SETAY_TEST_UNSET ?: 2};
		n = 1; f = 1.0;
	}`
	for filter, want := range map[string]string{
		".s1 == .s1, .s1 == .s2, .s1 != .s2": "true true false",
		".s1 == .s3, .s1 == .empty":          "false false",
		".empty == .empty":                   "true",
		"[.s1] == [.s2]":                     "true",
		"[.s1, .s2, .s3] | unique | length":  "2",
		".t1 == .t1, .t1 == .t2, .t1 == .t3": "true true false",
		".t1 < .t3, .t2 < .t3":               "true true",
		".bad1 == .bad1, .bad1 == .bad2":     "true false",
		".v1 == .v1, .v1 == .v2":             "true false",
		".n == .f, .s1 == .t1":               "true false",
	} {
		if got := strings.Join(evalToStrings(t, filter, src), " "); got != want {
			t.Errorf("%s: got %s, want %s", filter, got, want)
		}
	}
}
