package setay

import (
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aki-kuramoto/wantai"
)

func marshalLine(t *testing.T, v interface{}, opts ...MarshalOption) string {
	t.Helper()
	data, err := Marshal(v, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(string(data)), " ")
}

func TestDict(t *testing.T) {
	var d Dict
	if _, ok := d.Get("a"); ok || d.Len() != 0 || len(d.Keys()) != 0 {
		t.Error("the zero value is not empty")
	}
	d.Delete("a")
	for _, k := range []string{"c", "a", "b"} {
		d.Set(k, k+"1")
	}
	d.Set("a", nil)
	if v, ok := d.Get("a"); v != nil || !ok {
		t.Errorf("a = %v, %v", v, ok)
	}
	d.Keys()[0] = "changed"
	if got := d.Keys(); !reflect.DeepEqual(got, []string{"c", "a", "b"}) {
		t.Errorf("keys = %v", got)
	}
	d.Delete("c")
	d.Set("c", 1)
	if got := d.Keys(); !reflect.DeepEqual(got, []string{"a", "b", "c"}) || d.Len() != 3 {
		t.Errorf("keys after Delete and Set = %v", got)
	}
}

const orderedInput = `{ z = 1; a = { y = [{ d = 1; c = null; }]; x; }; "k 1" = 'v'; m = {}; }`

// Every dict that goes into an interface is a *Dict in the order of the document.
func TestUnmarshalYieldsDicts(t *testing.T) {
	check := func(name string, v interface{}) {
		d, ok := v.(*Dict)
		if !ok {
			t.Fatalf("%s: got %T", name, v)
		}
		if got, want := marshalLine(t, d, InsertionOrder()), "{ z = 1; a = { y = [ { d = 1; c = null; }, ]; x = true; }; 'k 1' = 'v'; m = { }; }"; got != want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, want)
		}
	}
	var d Dict
	var p *Dict
	var i interface{}
	for name, target := range map[string]interface{}{"Dict": &d, "*Dict": &p, "any": &i} {
		if err := Unmarshal([]byte(orderedInput), target); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	check("Dict", &d)
	check("*Dict", p)
	check("any", i)

	src := "{ v = " + orderedInput + "; }"
	var m map[string]interface{}
	var s struct {
		V Dict
		W *Dict
	}
	var l struct{ V map[string]interface{} }
	if err := Unmarshal([]byte(src), &m); err != nil {
		t.Fatal(err)
	}
	if err := Unmarshal([]byte("{ V = "+orderedInput+"; W = null; }"), &s); err != nil || s.W != nil {
		t.Fatal(err, s.W)
	}
	check("map", m["v"])
	check("field", &s.V)

	// A map type that the target names stays a map.
	if err := Unmarshal([]byte(src), &l); err != nil || l.V["z"] != int64(1) {
		t.Errorf("got %v, %v", l, err)
	}

	doc, err := ParseDocument(src)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := doc.Field("v")
	var fromNode interface{}
	if err := n.Unmarshal(&fromNode); err != nil {
		t.Fatal(err)
	}
	check("Node", fromNode)
}

func TestUnmarshalIntoFilledDict(t *testing.T) {
	var d Dict
	d.Set("b", 1)
	d.Set("a", 1)
	if err := Unmarshal([]byte("{ c = 3; b = 2; }"), &d); err != nil {
		t.Fatal(err)
	}
	if got, want := marshalLine(t, d, InsertionOrder()), "{ b = 2; a = 1; c = 3; }"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	t.Setenv("SETAY_TEST_K", "a")
	duplicatesOf(t, Unmarshal([]byte(`{ a = 1; "${SETAY_TEST_K}" = 2; }`), &d))
}

func TestMarshalOrder(t *testing.T) {
	type S struct {
		Z int
		D Dict
		M map[string]int
		A map[string]struct{}
	}
	s := S{M: map[string]int{}, A: map[string]struct{}{}}
	for _, k := range strings.Split("h b g a f c e d", " ") {
		s.D.Set(k, 1)
		s.M[k] = 1
		s.A[k] = struct{}{}
	}
	sorted := "{ a = 1; b = 1; c = 1; d = 1; e = 1; f = 1; g = 1; h = 1; }"
	rest := "; M = " + sorted + "; A = { 'a'=; 'b'=; 'c'=; 'd'=; 'e'=; 'f'=; 'g'=; 'h'=; }; }"
	want := "{ Z = 0; D = " + sorted + rest
	inserted := "{ Z = 0; D = { h = 1; b = 1; g = 1; a = 1; f = 1; c = 1; e = 1; d = 1; }" + rest
	for i := 0; i < 20; i++ {
		for _, c := range []struct {
			opts []MarshalOption
			want string
		}{
			{nil, want},
			{[]MarshalOption{SortedOrder()}, want},
			{[]MarshalOption{InsertionOrder()}, inserted},
			{[]MarshalOption{Unordered(), InsertionOrder()}, inserted},
		} {
			if got := marshalLine(t, s, c.opts...); got != c.want {
				t.Fatalf("\n got %s\nwant %s", got, c.want)
			}
		}
	}

	// Unordered differs from call to call, but has the same content.
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		data, err := Marshal(s, Unordered())
		if err != nil {
			t.Fatal(err)
		}
		seen[string(data)] = true
		var back S
		if err := Unmarshal(data, &back); err != nil || marshalLine(t, back) != want {
			t.Fatalf("read back %s: %v", data, err)
		}
	}
	if len(seen) < 2 {
		t.Error("Unordered always gives the same order")
	}

	file := filepath.Join(t.TempDir(), "x.setay")
	if err := MarshalFile(file, &s.D, InsertionOrder()); err != nil {
		t.Fatal(err)
	}
	var back Dict
	if err := UnmarshalFile(file, &back); err != nil || !reflect.DeepEqual(back.Keys(), s.D.Keys()) {
		t.Errorf("got %v, %v", back.Keys(), err)
	}
}

func TestSortedKeyTypes(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, 1, d, 0, 0, 0, 0, time.UTC) }
	set := struct{}{}
	for _, c := range []struct {
		v    interface{}
		want string
	}{
		{map[int]int{10: 0, 9: 0, -1: 0}, "{ '-1' = 0; '9' = 0; '10' = 0; }"},
		{map[uint64]int{math.MaxUint64: 0, math.MaxUint64 - 1: 0}, "{ '18446744073709551614' = 0; '18446744073709551615' = 0; }"},
		{map[float64]int{1.5: 0, -2: 0, 10: 0}, "{ '-2' = 0; '1.5' = 0; '10' = 0; }"},
		{map[bool]int{true: 0, false: 0}, "{ false = 0; true = 0; }"},
		{map[time.Time]int{day(10): 0, day(9): 0}, "{ '2026-01-09 00:00:00' = 0; '2026-01-10 00:00:00' = 0; }"},
		{struct {
			S map[wantai.UtcSecTsU32]struct{}
		}{map[wantai.UtcSecTsU32]struct{}{200: set, 100: set}},
			`{ S = { UtcTs("1970-01-01 00:01:40")=; UtcTs("1970-01-01 00:03:20")=; }; }`},
		{struct{ S map[interface{}]struct{} }{map[interface{}]struct{}{"b": set, 10: set, 9.5: set, nil: set, true: set, "a": set, int64(9): set}},
			"{ S = { null=; true=; 9=; 9.5=; 10=; 'a'=; 'b'=; }; }"},
	} {
		for i := 0; i < 20; i++ {
			if got := marshalLine(t, c.v); got != c.want {
				t.Fatalf("\n got %s\nwant %s", got, c.want)
			}
		}
	}
	if _, err := Marshal(map[float64]int{math.NaN(): 1, 1: 1, 2: 2}); err == nil {
		t.Error("a NaN key is accepted")
	}
}

func TestDictAsValue(t *testing.T) {
	inner := &Dict{}
	inner.Set("b", 1)
	inner.Set("a", []interface{}{Dict{}, (*Dict)(nil)})
	type S struct {
		D Dict  `setay:"d,omitempty"`
		P *Dict `setay:"p,omitempty"`
		L []*Dict
	}
	if got, want := marshalLine(t, S{L: []*Dict{inner}}), "{ L = [ { a = [ { }, null, ]; b = 1; }, ]; }"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	inner.Set("self", inner)
	if _, err := Marshal(inner); err == nil {
		t.Error("a dict that contains itself is accepted")
	}
	if _, err := Marshal((*Dict)(nil)); err == nil {
		t.Error("a nil document is accepted")
	}
}

func TestDictConversions(t *testing.T) {
	var d *Dict
	if err := Unmarshal([]byte(orderedInput), &d); err != nil {
		t.Fatal(err)
	}
	want := map[string]interface{}{"z": int64(1), "k 1": "v", "m": map[string]interface{}{},
		"a": map[string]interface{}{"x": true, "y": []interface{}{map[string]interface{}{"d": int64(1), "c": nil}}}}
	if got := d.ToMap(); !reflect.DeepEqual(got, want) {
		t.Errorf("ToMap: got %#v", got)
	}
	data, err := json.Marshal(d)
	if want := `{"z":1,"a":{"y":[{"d":1,"c":null}],"x":true},"k 1":"v","m":{}}`; err != nil || string(data) != want {
		t.Errorf("JSON: got %s, %v, want %s", data, err, want)
	}
	if got := fmt.Sprint(d); !strings.HasPrefix(got, "{\n\tz = 1;") || !strings.HasSuffix(got, "}") {
		t.Errorf("String: got %s", got)
	}
	if got := fmt.Sprint((*Dict)(nil)); got != "null" {
		t.Errorf("String of nil: got %s", got)
	}
}
