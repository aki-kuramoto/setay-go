package setay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
)

// Dict is a setay dict: string keys with values of any type, which remembers the
// order in which the keys were first set. Unmarshal yields a *Dict wherever it
// decodes a dict into an interface, in the order of the document.
//
// The zero value is an empty dict ready to use. Use it through a pointer: a copy
// of the struct shares some of its state with the original.
type Dict struct {
	keys   []string // in insertion order
	values map[string]interface{}
}

var dictType = reflect.TypeOf(Dict{})

// Set sets the value of key. A new key goes to the end; an existing one keeps
// its place.
func (d *Dict) Set(key string, value interface{}) {
	if _, ok := d.values[key]; !ok {
		if d.values == nil {
			d.values = make(map[string]interface{})
		}
		d.keys = append(d.keys, key)
	}
	d.values[key] = value
}

// Get returns the value of key, and whether there is one.
func (d *Dict) Get(key string) (value interface{}, ok bool) {
	value, ok = d.values[key]
	return value, ok
}

// Delete removes key, if present. Setting it again puts it at the end.
func (d *Dict) Delete(key string) {
	if _, ok := d.values[key]; !ok {
		return
	}
	delete(d.values, key)
	for i, k := range d.keys {
		if k == key {
			d.keys = append(d.keys[:i], d.keys[i+1:]...)
			return
		}
	}
}

// Len returns the number of keys.
func (d *Dict) Len() int { return len(d.keys) }

// Keys returns the keys in insertion order. The slice is the caller's own.
func (d *Dict) Keys() []string {
	return append([]string{}, d.keys...)
}

// ToMap returns the content as a map[string]interface{}, without the order. Dicts
// inside it, directly or in lists, are converted as well.
func (d *Dict) ToMap() map[string]interface{} {
	m := make(map[string]interface{}, len(d.keys))
	for k, v := range d.values {
		m[k] = dictsToMaps(v)
	}
	return m
}

func dictsToMaps(v interface{}) interface{} {
	switch v := v.(type) {
	case *Dict:
		if v == nil {
			return nil
		}
		return v.ToMap()
	case Dict:
		return v.ToMap()
	case []interface{}:
		if v == nil {
			return v
		}
		list := make([]interface{}, len(v))
		for i, item := range v {
			list[i] = dictsToMaps(item)
		}
		return list
	}
	return v
}

// String returns the dict in setay notation, in insertion order.
func (d *Dict) String() string {
	if d == nil {
		return "null"
	}
	text, err := Marshal(d, InsertionOrder())
	if err != nil {
		return fmt.Sprintf("Dict(%v)", err)
	}
	return string(bytes.TrimSuffix(text, []byte("\n")))
}

// MarshalJSON writes a JSON object, in insertion order.
func (d Dict) MarshalJSON() ([]byte, error) {
	var out bytes.Buffer
	out.WriteByte('{')
	for i, k := range d.keys {
		if i > 0 {
			out.WriteByte(',')
		}
		key, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		value, err := json.Marshal(d.values[k])
		if err != nil {
			return nil, err
		}
		out.Write(key)
		out.WriteByte(':')
		out.Write(value)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}
