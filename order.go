package setay

import (
	"math"
	"math/big"
	"reflect"
	"sort"
	"time"
)

// MarshalOption configures a Marshal (or MarshalIndent, MarshalFile, or
// MarshalFilePerm) call. Of several options for the order, the last one counts.
type MarshalOption func(*marshaler)

type keyOrder int

const (
	sortedOrder keyOrder = iota
	insertionOrder
	unordered
)

// SortedOrder makes Marshal write the keys of dicts and the elements of sets in
// sorted order, so that equal values give equal output. This is the default.
// Text sorts by its bytes, numbers by size, and timestamps by time. Struct fields
// always come in the order of their declaration, whatever the option.
func SortedOrder() MarshalOption {
	return func(m *marshaler) { m.order = sortedOrder }
}

// InsertionOrder makes Marshal write each Dict in the order in which its keys
// were set, or read. Go maps, including sets, do not remember any such order and
// are sorted.
func InsertionOrder() MarshalOption {
	return func(m *marshaler) { m.order = insertionOrder }
}

// Unordered makes Marshal write dicts and sets in whatever order Go iterates
// over a map, which differs from call to call. It saves the sorting.
func Unordered() MarshalOption {
	return func(m *marshaler) { m.order = unordered }
}

// dictKeys returns the keys of d in the order to write them in.
func (m *marshaler) dictKeys(d *Dict) []string {
	switch m.order {
	case insertionOrder:
		return d.keys
	case unordered:
		keys := make([]string, 0, len(d.values))
		for k := range d.values {
			keys = append(keys, k)
		}
		return keys
	}
	keys := d.Keys()
	sort.Strings(keys)
	return keys
}

// mapKeys returns the keys of a map in the order to write them in.
func (m *marshaler) mapKeys(v reflect.Value) []reflect.Value {
	keys := v.MapKeys()
	if m.order != unordered {
		sortKeys := make([]sortKey, len(keys))
		for i, k := range keys {
			sortKeys[i] = sortKeyOf(k)
		}
		sort.Sort(byKey{keys, sortKeys})
	}
	return keys
}

type byKey struct {
	keys     []reflect.Value
	sortKeys []sortKey
}

func (b byKey) Len() int           { return len(b.keys) }
func (b byKey) Less(i, j int) bool { return b.sortKeys[i].less(b.sortKeys[j]) }
func (b byKey) Swap(i, j int) {
	b.keys[i], b.keys[j] = b.keys[j], b.keys[i]
	b.sortKeys[i], b.sortKeys[j] = b.sortKeys[j], b.sortKeys[i]
}

// sortKey is what a map key is sorted by. Keys of different kinds, which only a
// map with interface keys has, are grouped by class.
type sortKey struct {
	class keyClass
	num   *big.Float // of a bool, too
	time  time.Time
	text  string
}

type keyClass int

const (
	nullKey keyClass = iota
	boolKey
	numberKey
	timeKey
	textKey
	otherKey // cannot be written, so its place does not matter
)

func (a sortKey) less(b sortKey) bool {
	if a.class != b.class {
		return a.class < b.class
	}
	switch a.class {
	case boolKey, numberKey:
		return a.num.Cmp(b.num) < 0
	case timeKey:
		return a.time.Before(b.time)
	case textKey:
		return a.text < b.text
	}
	return false
}

func sortKeyOf(key reflect.Value) sortKey {
	if key.Kind() == reflect.Interface {
		if key.IsNil() {
			return sortKey{class: nullKey}
		}
		key = key.Elem()
	}
	if key.Kind() != reflect.Ptr {
		if t, ok := key.Interface().(time.Time); ok {
			return sortKey{class: timeKey, time: t}
		}
		if tt, ok := key.Interface().(toTimer); ok {
			return sortKey{class: timeKey, time: tt.ToTime()}
		}
	}
	switch key.Kind() {
	case reflect.Bool:
		n := new(big.Float)
		if key.Bool() {
			n.SetInt64(1)
		}
		return sortKey{class: boolKey, num: n}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return sortKey{class: numberKey, num: new(big.Float).SetInt64(key.Int())}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return sortKey{class: numberKey, num: new(big.Float).SetUint64(key.Uint())}
	case reflect.Float32, reflect.Float64:
		if !math.IsNaN(key.Float()) {
			return sortKey{class: numberKey, num: new(big.Float).SetFloat64(key.Float())}
		}
	case reflect.String:
		return sortKey{class: textKey, text: key.String()}
	}
	return sortKey{class: otherKey}
}
