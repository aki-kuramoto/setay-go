package main

import (
	"strings"
	"testing"
)

const filterInput = `{
	z = 1; l = [3, 10, 9]; tags = ["x", "a"]; d = { b = 1; a = 2; }; n = null; "" = 5; t = true; s = "a"; not = 6;
	rows = [{ k = "b"; v = 10; }, { k = "a"; v = 2; }, { k = "b"; v = 9; }];
	"${SETAY_TEST_UNSET}" = "${SETAY_TEST_UNSET}";
}`

// evalOne joins all outputs of a filter, or returns its error.
func evalOne(expr, input string) (string, error) {
	fil, err := parseFilter(expr)
	if err != nil {
		return "", err
	}
	val, err := parseSetayToValue(input, false)
	if err != nil {
		return "", err
	}
	results, err := evalFilter(fil, val, evalContext{})
	if err != nil {
		return "", err
	}
	var out []string
	for _, r := range results {
		out = append(out, valueToSetayString(r))
	}
	return strings.Join(out, " "), nil
}

func TestFilters(t *testing.T) {
	for _, c := range [][2]string{
		// Syntax.
		{`[]`, `[  ]`}, {`[] | length`, `0`},
		{`.t | not`, `false`}, {`[.t, .n | not]`, `[ true, true ]`}, {`not .t`, `false`}, {`if .t | not then 1 else 2 end`, `2`},
		{`if . then 1 else 2 end`, `1`}, {`.not`, `6`}, {`{not} | .not`, `6`}, {`.d.b`, `1`}, {`.d .b`, `1`},
		{`-1 + 2`, `1`}, {`-.z`, `-1`}, {`.l[-1]`, `9`}, {`3 - -1`, `4`}, {`-1.5e2`, `-150.0`},
		{`2 * 3 + 4 * 5`, `26`}, {`7 / 2, 6 / 2, 7 % 4`, `3.5 3 3`}, {`(1 + 2) * 3`, `9`}, {`1e3`, `1000.0`},
		{`.d | [..] | length`, `3`},
		{`"\u3042\uD83D\uDE00\x41\t\$\"\/"`, `'あ😀A\t$"/'`},
		// Every output counts, not just the first.
		{`.tags[] == "a"`, `false true`}, {`select(.tags[] == "a") | .z`, `1`},
		{`(1, 2) + (10, 20)`, `11 12 21 22`},
		{`{a: .l[]}`, `{ a = 3 } { a = 10 } { a = 9 }`}, {`{(.tags[]): 1}`, `{ x = 1 } { a = 1 }`},
		{`{a: (1, 2), b: (3, 4)} | .a * 10 + .b`, `13 23 14 24`}, {`{a: empty}`, `{ a = null }`},
		{`(.l[], 1), (.l[], 2)`, `3 10 9 1 3 10 9 2`},
		// Text of numbers and the like is not dropped.
		{`.l | join(",")`, `"3,10,9"`}, {`["a", null, true, 1.5] | join("-")`, `"a--true-1.5"`},
		{`with_entries(.) == .`, `true`}, {`[{name: 1, value: 2}, {key: "k"}] | from_entries`, `{ "1" = 2; k = null }`},
		// Order.
		{`.l | sort`, `[ 3, 9, 10 ]`}, {`["a!", "a", "a\n"] | sort`, `[ "a", "a\n", "a!" ]`},
		{`[["b", 10], ["b", 2], ["a", 3]] | sort`, `[ [ "a", 3 ], [ "b", 2 ], [ "b", 10 ] ]`},
		{`[.rows | sort_by(.k, .v) | .[] | .v]`, `[ 2, 9, 10 ]`}, {`[.rows | sort_by(.k) | .[] | .v]`, `[ 2, 10, 9 ]`},
		{`.rows | group_by(.k) | map(length)`, `[ 2, 1 ]`},
		{`.rows | min_by(.v) | .v`, `2`}, {`.rows | max_by(.v) | .v`, `10`},
		// Builtins.
		{`[[[1]], 2] | flatten(1)`, `[ [ 1 ], 2 ]`}, {`[[[1]], 2] | flatten`, `[ 1, 2 ]`}, {`[[1]] | flatten(0)`, `[ [ 1 ] ]`},
		{`.d | add`, `3`}, {`null | add`, `null`},
		{`[range(5; 0; -2)]`, `[ 5, 3, 1 ]`}, {`[range(2.5)]`, `[ 0, 1, 2 ]`}, {`[range(0; 1; 0.25)]`, `[ 0.0, 0.25, 0.5, 0.75 ]`},
		{`[range(9007199254740992; 9007199254740994)] | length`, `2`},
		{`"ÉAz" | (ascii_downcase, ascii_upcase)`, `"Éaz" "ÉAZ"`},
		{`env | has("")`, `false`},
		{`"x-1" | (startswith("x"), ltrimstr("x-"), split("-"))`, `true "1" [ "x", "1" ]`},
		{`try error("m") catch .`, `"m"`}, {`try error({a: 1}) catch .`, `'{ a = 1 }'`},
	} {
		if got, err := evalOne(c[0], filterInput); err != nil || got != c[1] {
			t.Errorf("%s: got %s, %v, want %s", c[0], got, err, c[1])
		}
	}
}

// What cannot be done is an error, never a result that looks like one.
func TestFilterErrors(t *testing.T) {
	for _, expr := range []string{
		`.l | lenght`, `del(.z)`, `foo`, `length(1)`, `map`, `range(1; 2; 3; 4)`, `$nope`, `@`, `.z = 2`, `!`, `$`, ``,
		`"abc`, `'abc`, `'`, `"\q"`, `"\u12"`, `"\uD83D"`, `"\(.a)"`, `"\`, `.l[1.5]`, `.l[99999999999999999999]`, `{("k")}`, `. foo`,
		`{(1): 2}`, `.s | startswith(1)`, `.s | split(1)`, `.l | join(1)`, `[[1]] | join(",")`, `has(1)`,
		`[1] | from_entries`, `[{value: 1}] | from_entries`, `.rows | sort_by(.k.x)`, `.rows | group_by(.k.x)`, `.rows | min_by(.k.x)`,
		`[range(0; 1; 0)]`, `[range("a")]`, `[range(1e300; 2e300; 1.5)]`, `.l | flatten(-1)`, `.s | add`, `.s | ltrimstr(error("x"))`,
		`"inf" | tonumber`, `"NaN" | tonumber`, `1e999`, `1e308 * 10.0`, `1 % 0`, `"a" * 2`,
	} {
		if got, err := evalOne(expr, filterInput); err == nil {
			t.Errorf("%s: got %s, want an error", expr, got)
		}
	}
	if _, err := evalOne(".s.x", filterInput); err == nil || !strings.Contains(err.Error(), `"x" of string`) {
		t.Errorf("the error does not say what .s is: %v", err)
	}
}

func TestOutputOptions(t *testing.T) {
	val, err := parseSetayToValue(`{ b = [{ d = 1; c = 2; }]; a = "${SETAY_TEST_UNSET}"; t = UtcTs("2026-01-02 03:04:05.25"); u = UtcTs("${SETAY_TEST_UNSET}"); }`, false)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := valueToSetayString(val.sortedCopy()), `{ a = "${SETAY_TEST_UNSET}"; b = [ { c = 2; d = 1 } ]; t = UtcTs("2026-01-02 03:04:05.25"); u = UtcTs("${SETAY_TEST_UNSET}") }`; got != want {
		t.Errorf("sorted:\n got %s\nwant %s", got, want)
	}
	for _, c := range []struct {
		opts outputOptions
		want string
	}{
		{outputOptions{compact: true}, `{"b":[{"d":1,"c":2}],"a":"${SETAY_TEST_UNSET}","t":"2026-01-02T03:04:05.25Z","u":"${SETAY_TEST_UNSET}"}`},
		{outputOptions{compact: true, sortKeys: true}, `{"a":"${SETAY_TEST_UNSET}","b":[{"c":2,"d":1}],"t":"2026-01-02T03:04:05.25Z","u":"${SETAY_TEST_UNSET}"}`},
	} {
		if got, err := valueToJSON(val, c.opts); err != nil || string(got) != c.want {
			t.Errorf("JSON:\n got %s, %v\nwant %s", got, err, c.want)
		}
	}
	if _, err := parseSetayToValue("{\n t = UtcTs('x'); }", false); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("got %v, want an invalid time error", err)
	}
}

// builtinArity and evalBuiltin must know the same functions.
func TestBuiltinTable(t *testing.T) {
	dot := &filter{kind: fIdentity}
	for name, arity := range builtinArity {
		if name == "recurse" {
			continue // recurse(.) does not end
		}
		args := make([]*filter, arity[0])
		for i := range args {
			args[i] = dot
		}
		_, err := evalBuiltin(&filter{kind: fBuiltin, builtinName: name, builtinArgs: args}, &Value{kind: kindNull}, evalContext{})
		if err != nil && strings.Contains(err.Error(), "unknown function") {
			t.Errorf("%s is not implemented", name)
		}
	}
}
