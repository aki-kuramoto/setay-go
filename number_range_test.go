package setay

import (
	"errors"
	"math"
	"strconv"
	"testing"
	"time"

	"github.com/aki-kuramoto/wantai"
)

func TestIntegerExtremesRoundTrip(t *testing.T) {
	type S struct {
		I8  int8
		I64 int64
		U8  uint8
		U64 uint64
		L   []uint64
		F   float32
	}
	for _, in := range []S{
		{math.MinInt8, math.MinInt64, math.MaxUint8, math.MaxUint64, []uint64{1 << 63}, math.MaxFloat32},
		{math.MaxInt8, math.MaxInt64, 0, 1 << 63, []uint64{0}, -math.MaxFloat32},
	} {
		data, err := Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		var out S
		if err := Unmarshal(data, &out); err != nil {
			t.Fatal(err)
		}
		if out.I8 != in.I8 || out.I64 != in.I64 || out.U8 != in.U8 || out.U64 != in.U64 || out.L[0] != in.L[0] || out.F != in.F {
			t.Errorf("got %+v, want %+v", out, in)
		}
	}
}

func TestIntegerPrefixes(t *testing.T) {
	var s struct{ N uint64 }
	for text, want := range map[string]uint64{
		"0xFFFFFFFFFFFFFFFF": math.MaxUint64, "0b11": 3, "0o17": 15, "0d18446744073709551615": math.MaxUint64,
		"008": 8, "-0": 0, "0": 0,
	} {
		if err := Unmarshal([]byte("{ N = "+text+"; }"), &s); err != nil || s.N != want {
			t.Errorf("%s: got %d, %v", text, s.N, err)
		}
	}
	var i struct{ N int64 }
	if err := Unmarshal([]byte("{ N = -0x8000000000000000; }"), &i); err != nil || i.N != math.MinInt64 {
		t.Errorf("got %d, %v", i.N, err)
	}
}

func TestNumberOutOfRange(t *testing.T) {
	for text, v := range map[string]any{
		"300":                   &struct{ N uint8 }{},
		"128":                   &struct{ N int8 }{},
		"-129":                  &struct{ N int8 }{},
		"-1":                    &struct{ N uint64 }{},
		"18446744073709551616":  &struct{ N uint64 }{},
		"9223372036854775808":   &struct{ N int64 }{},
		"-9223372036854775809":  &struct{ N int64 }{},
		"1e300":                 &struct{ N float32 }{},
		"1e400":                 &struct{ N float64 }{},
		"-9223372036854775810":  &map[string]any{},
		"[ 1, 256 ]":            &struct{ N []byte }{},
		"{ 256=; }":             &struct{ N map[uint8]struct{} }{},
		`${SETAY_UNSET ?: 256}`: &struct{ N uint8 }{},
	} {
		if err := Unmarshal([]byte("{ N = "+text+"; }"), v); !errors.Is(err, strconv.ErrRange) {
			t.Errorf("%s: got %+v, error %v", text, v, err)
		}
	}
}

func TestAnyInteger(t *testing.T) {
	var m map[string]any
	if err := Unmarshal([]byte("{ a = 9223372036854775807; b = 9223372036854775808; c = -9223372036854775808; }"), &m); err != nil {
		t.Fatal(err)
	}
	if m["a"] != int64(math.MaxInt64) || m["b"] != uint64(1<<63) || m["c"] != int64(math.MinInt64) {
		t.Errorf("got %#v", m)
	}
}

func TestTimestampOutOfRange(t *testing.T) {
	for text, v := range map[string]any{
		`UtcTs("2300-01-01 00:00:00")`: &struct{ T wantai.UtcNanoTs }{},
		`UtcTs("2039-01-01 00:00:00")`: &struct{ T wantai.UtcSecTsS32 }{},
		`UtcTs("1969-01-01 00:00:00")`: &struct{ T wantai.UtcSecTsU32 }{},
	} {
		if err := Unmarshal([]byte("{ T = "+text+"; }"), v); !errors.Is(err, strconv.ErrRange) {
			t.Errorf("%s: got %+v, error %v", text, v, err)
		}
	}
}

func TestMarshalNotFinite(t *testing.T) {
	for _, f := range []float64{math.Inf(1), math.Inf(-1), math.NaN()} {
		for _, v := range []any{
			struct{ F float64 }{f}, map[string][]float64{"a": {f}}, map[float64]int{f: 1},
			map[string]any{"a": map[float64]struct{}{f: {}}},
		} {
			if data, err := Marshal(v); err == nil {
				t.Errorf("%T: wrote %q", v, data)
			}
		}
	}
}

type namedKey string
type stringerKey int

func (stringerKey) String() string { return "not the number" }

func roundTripMap[K comparable](t *testing.T, key K) {
	t.Helper()
	data, err := Marshal(map[string]any{"m": map[K]string{key: "x"}})
	if err != nil {
		t.Errorf("%T: %v", key, err)
		return
	}
	var out struct {
		M map[K]string `setay:"m"`
	}
	if err := Unmarshal(data, &out); err != nil || len(out.M) != 1 || out.M[key] != "x" {
		t.Errorf("%T: %s -> %v, %v", key, data, out.M, err)
	}
}

func TestMapKeysRoundTrip(t *testing.T) {
	roundTripMap(t, "a")
	roundTripMap(t, namedKey("a b"))
	roundTripMap(t, stringerKey(3))
	roundTripMap(t, -1)
	roundTripMap(t, uint64(math.MaxUint64))
	roundTripMap(t, int64(math.MinInt64))
	roundTripMap(t, 1.5)
	roundTripMap(t, float32(0.1))
	roundTripMap(t, true)
	roundTripMap(t, any("a"))
	roundTripMap(t, time.Date(2026, 12, 3, 1, 2, 3, 0, time.UTC))
	roundTripMap(t, wantai.FromTimeMillis(time.Date(2026, 12, 3, 1, 2, 3, 0, time.UTC)))
}

func TestMapKeyErrors(t *testing.T) {
	for _, v := range []any{&map[int]int{}, &map[uint8]int{}, &map[bool]int{}, &map[[1]int]int{}, &map[struct{}]int{}, &map[error]int{}} {
		if err := Unmarshal([]byte("{ '256x' = 1; }"), v); err == nil {
			t.Errorf("%T: no error", v)
		}
	}
	if err := Unmarshal([]byte("{ '256' = 1; }"), &map[uint8]int{}); !errors.Is(err, strconv.ErrRange) {
		t.Errorf("error = %v", err)
	}
	if _, err := Marshal(map[[1]int]int{{1}: 1}); err == nil {
		t.Error("marshaled an array key")
	}
}
