package setay

import (
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aki-kuramoto/wantai"
)

func TestArrays(t *testing.T) {
	type S struct {
		A [3]int
		B [0]int
		C [2][2]string
		D [][2]int
		E [12]byte
		F *[1]time.Time
	}
	in := S{A: [3]int{1, 2, 3}, C: [2][2]string{{"a", "b"}, {"c", "d"}}, D: [][2]int{{1, 2}}, E: [12]byte{11: 255},
		F: &[1]time.Time{time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}}
	data, err := Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out S
	if err := Unmarshal(data, &out); err != nil || !reflect.DeepEqual(in, out) {
		t.Errorf("%s -> %+v, %v", data, out, err)
	}

	s := struct{ A [3]int }{[3]int{7, 8, 9}}
	if err := Unmarshal([]byte("{ A = [ 1 ]; }"), &s); err != nil || s.A != [3]int{1, 0, 0} {
		t.Errorf("got %v, %v", s, err)
	}
	if err := Unmarshal([]byte("{ A = [ 1, 2, 3, 4 ]; }"), &s); err == nil {
		t.Errorf("a list too long was accepted: %v", s)
	}
}

func TestInvalidUTF8(t *testing.T) {
	for _, v := range []any{struct{ A string }{"a\xffb"}, map[string]int{"\xff": 1}, map[string][]string{"a": {"\xff"}}} {
		if data, err := Marshal(v); err == nil {
			t.Errorf("wrote %q", data)
		}
	}
}

func TestSubSecondsRoundTrip(t *testing.T) {
	type S struct {
		T  time.Time
		N  wantai.UtcNanoTs
		L  []time.Time
		MN map[wantai.UtcNanoTs]int
		MT map[time.Time]int
		ST map[time.Time]struct{}
	}
	for _, ns := range []int{0, 1, 120000000, 999999999} {
		tm := time.Date(2026, 12, 3, 1, 2, 3, ns, time.UTC)
		n := wantai.FromTime(tm)
		in := S{tm, n, []time.Time{tm}, map[wantai.UtcNanoTs]int{n: 1, n + 1: 2}, map[time.Time]int{tm: 1}, map[time.Time]struct{}{tm: {}}}
		data, err := Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		var out S
		if err := Unmarshal(data, &out); err != nil || !reflect.DeepEqual(in, out) {
			t.Errorf("%s -> %+v, %v", data, out, err)
		}
	}
	if _, err := Marshal(struct{ T time.Time }{time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)}); err == nil {
		t.Error("marshaled the year 10000")
	}
}

type cycle struct{ L, R *cycle }

func TestDeepNesting(t *testing.T) {
	wrap := map[string]func(any) any{
		"dict": func(v any) any { return map[string]any{"a": v} },
		"last": func(v any) any {
			return struct {
				A int
				B any
			}{1, v}
		},
		"list": func(v any) any { return []any{v} },
		"mix":  func(v any) any { return []any{1, map[string]any{"a": v}} },
	}
	for name, f := range wrap {
		failed := false
		for _, n := range []int{100, 251, 333, 350, 700, 3000} {
			var v any = `\`
			for i := 0; i < n; i++ {
				v = f(v)
			}
			data, err := Marshal(map[string]any{"a": v})
			if err != nil {
				failed = true
				if !errors.Is(err, ErrDepthLimitExceeded) {
					t.Errorf("%s %d: %v", name, n, err)
				}
				continue
			}
			if failed {
				t.Errorf("%s %d: marshaled, though a shallower one was not", name, n)
			}
			if n > 400 {
				continue // Marshal has parsed it already
			}
			var out map[string]any
			if err := Unmarshal(data, &out); err != nil {
				t.Errorf("%s %d: wrote what cannot be read: %v", name, n, err)
			}
		}
		if !failed {
			t.Errorf("%s: no limit", name)
		}
	}

	c := &cycle{}
	c.L, c.R = c, c
	if _, err := Marshal(c); !errors.Is(err, ErrDepthLimitExceeded) {
		t.Errorf("cycle: %v", err)
	}
	self := []any{nil}
	self[0] = &self
	if _, err := Marshal(map[string]any{"a": self}); !errors.Is(err, ErrDepthLimitExceeded) {
		t.Errorf("slice cycle: %v", err)
	}
}

func TestDepthErrorIsReported(t *testing.T) {
	for _, pair := range [][2]string{{"[", "]"}, {"{ a = ", "; }"}, {"[ 1, ", "]"}} {
		for _, n := range []int{300, 400, 700} {
			src := ""
			end := ""
			for i := 0; i < n; i++ {
				src += pair[0]
				end += pair[1]
			}
			src = "{ a = " + src + "1" + end + "; }"
			var v any
			if err := Unmarshal([]byte(src), &v); err != nil && !errors.Is(err, ErrDepthLimitExceeded) {
				t.Errorf("%s x %d: %.200v", pair[0], n, err)
			}
		}
	}
	var v any
	if err := Unmarshal([]byte("{ a = '[[[[[['; b = ; }"), &v); err == nil || errors.Is(err, ErrDepthLimitExceeded) {
		t.Errorf("got %v", err)
	}
}

func TestReadInvalidUTF8(t *testing.T) {
	src := "# あ\n{ a = 'x\xffy'; }"
	var v any
	err := Unmarshal([]byte(src), &v)
	if err == nil || !strings.Contains(err.Error(), "0xFF at line 2, column 9") {
		t.Errorf("Unmarshal: %v", err)
	}
	if _, err := ParseDocument(src); err == nil {
		t.Error("ParseDocument accepted it")
	}
	// U+FFFD itself is an ordinary character.
	if err := Unmarshal([]byte("{ a = '\uFFFD'; }"), &v); err != nil {
		t.Error(err)
	}
	d, err := ParseDocument("{ a = 1; }")
	if err != nil {
		t.Fatal(err)
	}
	cs := d.Changes()
	node, ok := d.Field("a")
	if !ok {
		t.Fatal("no field")
	}
	err = cs.SetRaw(node, "'\xff'")
	if err == nil {
		_, err = cs.Apply()
	}
	if err == nil {
		t.Error("SetRaw accepted it")
	}
}

func TestPointers(t *testing.T) {
	type S struct {
		P ***int
		N **int
		L []**string
		M map[string]**bool
		T **time.Time
		U uintptr
	}
	n, str, b, tm := 1, "x", true, time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC)
	pn, ps, pb, pt := &n, &str, &b, &tm
	ppn := &pn
	in := S{P: &ppn, L: []**string{&ps}, M: map[string]**bool{"a": &pb}, T: &pt, U: 5}
	pin := &in
	data, err := Marshal(&pin)
	if err != nil {
		t.Fatal(err)
	}
	var out S
	if err := Unmarshal(data, &out); err != nil || !reflect.DeepEqual(in, out) {
		t.Errorf("%s -> %+v, %v", data, out, err)
	}

	var self any
	self = &self
	if _, err := Marshal(map[string]any{"a": self}); err == nil {
		t.Error("marshaled a pointer to itself")
	}
	for _, v := range []any{1i, make(chan int), func() {}, (chan int)(nil)} {
		if data, err := Marshal(map[string]any{"a": v, "l": []any{v}}); err == nil {
			t.Errorf("%T: wrote %s", v, data)
		}
	}
}

func TestPrefixedIntegerIntoFloat(t *testing.T) {
	for text, want := range map[string]float64{
		"0x10": 16, "-0x10": -16, "0b11": 3, "0o17": 15, "0d08": 8, "0xE": 14,
		"0x10000000000000000": 18446744073709551616, "16": 16, "008": 8, "1.5e1": 15,
	} {
		var s struct {
			A float64
			B float32
		}
		if err := Unmarshal([]byte("{ A = "+text+"; B = "+text+"; }"), &s); err != nil || s.A != want || s.B != float32(want) {
			t.Errorf("%s: got %v, %v", text, s, err)
		}
	}
	var s struct{ A float64 }
	if err := Unmarshal([]byte("{ A = 0x"+strings.Repeat("F", 300)+"; }"), &s); !errors.Is(err, strconv.ErrRange) {
		t.Errorf("got %v, %v", s, err)
	}
	for _, bad := range []string{"0x-5", "0x", "--1"} {
		if f, err := parseFloat(bad); err == nil {
			t.Errorf("%s: got %v", bad, f)
		}
	}
}

func TestNullPointer(t *testing.T) {
	n := 7
	out := struct{ A, B *int }{A: &n}
	if err := Unmarshal([]byte("{ A = null; B = null; }"), &out); err != nil || out.A != nil || out.B != nil || n != 7 {
		t.Errorf("got %v, n = %d, %v", out, n, err)
	}
}

func TestNilAndEmptyRoundTrip(t *testing.T) {
	type S struct {
		L []int
		M map[string]int
		T map[int]struct{}
		N [][]int
		A any
	}
	for _, in := range []S{
		{N: [][]int{nil, {}, {1}}},
		{L: []int{}, M: map[string]int{}, T: map[int]struct{}{}, N: [][]int{}, A: []any{}},
	} {
		data, err := Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		var out S
		if err := Unmarshal(data, &out); err != nil || !reflect.DeepEqual(in, out) {
			t.Errorf("%s -> %#v, %v", data, out, err)
		}
	}
	if data, err := Marshal((*S)(nil)); err == nil {
		t.Errorf("wrote %q", data)
	}
}

func TestSetKeys(t *testing.T) {
	n, tm := 1, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, v := range []any{
		map[*int]struct{}{&n: {}}, map[[1]int]struct{}{{1}: {}}, map[struct{ A int }]struct{}{{1}: {}},
		map[any]struct{}{&n: {}}, map[any]struct{}{[1]int{1}: {}}, map[*wantai.UtcNanoTs]struct{}{new(wantai.UtcNanoTs): {}},
	} {
		if data, err := Marshal(map[string]any{"a": v}); err == nil {
			t.Errorf("%T: wrote %s", v, data)
		}
	}
	in := map[string]any{"a": map[any]struct{}{nil: {}, int64(1): {}, "x": {}, true: {}, 1.5: {}, tm: {}}, "b": map[any]struct{}{}}
	data, err := Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := Unmarshal(data, &out); err != nil || !reflect.DeepEqual(in, out) {
		t.Errorf("%s -> %#v, %v", data, out, err)
	}
}
