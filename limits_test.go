package setay

import (
	"errors"
	"strings"
	"testing"
)

func TestLongString(t *testing.T) {
	type S struct{ A string }
	for _, ch := range []string{"あ"} {
		in := S{strings.Repeat(ch, maxStringItems)}
		data, err := Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		var out S
		if err := Unmarshal(data, &out); err != nil || out != in {
			t.Errorf("%q: the longest string does not round-trip: %v", ch, err)
		}
		if _, err := Marshal(S{in.A + ch}); !errors.Is(err, ErrRepeatLimitExceeded) {
			t.Errorf("%q: Marshal error = %v", ch, err)
		}
	}
	if _, err := Marshal(map[string]int{strings.Repeat("A", MaxRepeatCount): 1}); !errors.Is(err, ErrRepeatLimitExceeded) {
		t.Errorf("key: Marshal error = %v", err)
	}
}

func TestLimitErrorIsReported(t *testing.T) {
	long := strings.Repeat("A", MaxRepeatCount)
	for name, src := range map[string]string{
		"sq":      "{ a = '" + long + "'; }",
		"dq":      "{ a = \"" + long + "\"; }",
		"escape":  "{ a = '" + strings.Repeat(`\n`, MaxRepeatCount) + "'; }",
		"line":    "# " + long + "\n{ a = 1; }",
		"block":   "#{" + long + "}#{ a = 1; }",
		"spacing": strings.Repeat(" ", MaxRepeatCount) + "{ a = 1; }",
	} {
		if err := repeatLimitError(src); !errors.Is(err, ErrRepeatLimitExceeded) {
			t.Errorf("%s: repeatLimitError = %v", name, err)
		}
		if name != "sq" {
			continue // parsing input this long is slow, so once is enough
		}
		var v any
		if err := Unmarshal([]byte(src), &v); !errors.Is(err, ErrRepeatLimitExceeded) {
			t.Errorf("%s: Unmarshal error = %.200v", name, err)
		}
		if _, err := ParseDocument(src); !errors.Is(err, ErrRepeatLimitExceeded) {
			t.Errorf("%s: ParseDocument error = %.200v", name, err)
		}
	}
}

// The scanner alone: parsing a list this long takes gigabytes.
func TestRepeatLimitErrorContainers(t *testing.T) {
	list := func(n int) string { return "{ a = [" + strings.Repeat("1,", n) + "]; }" }
	set := func(n int) string { return "{ a = {" + strings.Repeat("1=;", n) + "}; }" }
	for name, f := range map[string]func(int) string{"list": list, "set": set} {
		if err := repeatLimitError(f(maxContainerItems)); err != nil {
			t.Errorf("%s: at the limit: %v", name, err)
		}
		if err := repeatLimitError(f(maxContainerItems + 1)); !errors.Is(err, ErrRepeatLimitExceeded) {
			t.Errorf("%s: over the limit: %v", name, err)
		}
	}
	if _, err := Marshal(map[string][]int{"a": make([]int, maxContainerItems+1)}); !errors.Is(err, ErrRepeatLimitExceeded) {
		t.Errorf("Marshal error = %v", err)
	}
}

func TestLargeInputKeepsItsSyntaxError(t *testing.T) {
	src := "{ a = '" + strings.Repeat("A", 600000) + "'; b = '" + strings.Repeat(`\x41`, 300000) + "'; c = ; }"
	var v any
	err := Unmarshal([]byte(src), &v)
	if err == nil || errors.Is(err, ErrRepeatLimitExceeded) {
		t.Errorf("error = %.200v", err)
	}
}
