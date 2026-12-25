package main

import (
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	setay "github.com/aki-kuramoto/setay-go"
)

// valueKind represents the type of a setayq runtime value.
type valueKind int

const (
	kindNull valueKind = iota
	kindBool
	kindNumber
	kindString
	kindArray
	kindDict
	kindSet
	kindTimestamp
	kindVarRef // unresolved ${VAR} reference
)

// Value is the runtime representation of a setay value inside setayq.
type Value struct {
	kind valueKind

	boolVal   bool
	numFloat  float64  // every number; see number.go
	intVal    *big.Int // the exact value of an integer, else nil
	strVal    string
	arrVal    []*Value
	dictKeys  []string            // ordered keys
	dictVals  map[string]*Value
	setKeys   []*Value
	tsVal     time.Time

	// written is how an unresolved ${VAR} reference, or a string holding some, is
	// written in setay, and keysWritten the same for dict keys, by key. The
	// text alone cannot tell a reference from the same characters meant literally.
	// They survive "+"; in other strings that a filter computes the text is literal.
	written     string
	keysWritten map[string]string
}

// setEntry sets a dict entry, replacing any with the same key in its place.
func (v *Value) setEntry(key, written string, val *Value) {
	if _, exists := v.dictVals[key]; !exists {
		v.dictKeys = append(v.dictKeys, key)
	}
	v.dictVals[key] = val
	delete(v.keysWritten, key)
	v.noteKeyWritten(key, written)
}

// copyDict copies a dict, sharing the values.
func (v *Value) copyDict() *Value {
	c := &Value{kind: kindDict, dictVals: make(map[string]*Value, len(v.dictVals))}
	for _, k := range v.dictKeys {
		c.setEntry(k, v.keysWritten[k], v.dictVals[k])
	}
	return c
}

// noteKeyWritten records how a key holding unresolved references is written.
func (v *Value) noteKeyWritten(key, written string) {
	if written == "" {
		return
	}
	if v.keysWritten == nil {
		v.keysWritten = make(map[string]string)
	}
	v.keysWritten[key] = written
}

func (v *Value) typeName() string {
	switch v.kind {
	case kindNull:
		return "null"
	case kindBool:
		return "boolean"
	case kindNumber:
		return "number"
	case kindString:
		return "string"
	case kindArray:
		return "array"
	case kindDict:
		return "object"
	case kindSet:
		return "set"
	case kindTimestamp:
		return "timestamp"
	case kindVarRef:
		return "variable"
	default:
		return "unknown"
	}
}

// ---- AST → Value conversion ----

// astConverter turns a parsed document into runtime Values. A Value holds one
// value per dict key, so repeated keys are collected in duplicates instead of
// being dropped unnoticed; path is where the conversion currently is.
type astConverter struct {
	src        []rune
	resolve    bool // replace ${VAR} references by their values
	path       []string
	duplicates []setay.DuplicateKey
	err        error // the first escape, number, or timestamp that has no value
}

// astToValue converts the root dict of a document. A key given twice in the same
// dict is a *setay.DuplicateKeysError, as it is for the library.
func astToValue(dict *setay.DefSetayDict, src []rune, resolveVars bool) (*Value, error) {
	c := &astConverter{src: src, resolve: resolveVars}
	v := c.dictToValue(dict)
	if c.err != nil {
		return nil, c.err
	}
	if len(c.duplicates) > 0 {
		return nil, &setay.DuplicateKeysError{Keys: c.duplicates}
	}
	return v, nil
}

// at runs convert with seg added to the path.
func (c *astConverter) at(seg string, convert func() *Value) *Value {
	c.path = append(c.path, seg)
	defer func() { c.path = c.path[:len(c.path)-1] }()
	return convert()
}

// dictToValue converts a parsed SetayDict AST node into a runtime Value.
func (c *astConverter) dictToValue(dict *setay.DefSetayDict) *Value {
	v := &Value{
		kind:     kindDict,
		dictKeys: nil,
		dictVals: make(map[string]*Value),
	}
	if len(dict.Entries) == 0 {
		return v
	}
	entries := dict.Entries[0]
	firstLines := make(map[string]int)
	addEntry := func(entry *setay.DefSetayDictEntry) {
		key, written := c.keyText(entry.Key)
		line := int(entry.Key.Authority.StartedLineNum)
		var val *Value
		if len(entry.Assign) == 0 {
			// Flag entry (a key alone): denotes the boolean true.
			val = &Value{kind: kindBool, boolVal: true}
		} else {
			val = c.at(key, func() *Value { return c.valueToValue(entry.Assign[0].Value) })
		}
		if firstLine, exists := firstLines[key]; exists {
			path := strings.Join(append(c.path[:len(c.path):len(c.path)], key), ".")
			c.duplicates = append(c.duplicates, setay.DuplicateKey{
				Path: path, Line: line, FirstPath: path, FirstLine: firstLine,
			})
			return
		}
		firstLines[key] = line
		v.dictKeys = append(v.dictKeys, key)
		v.dictVals[key] = val
		v.noteKeyWritten(key, written)
	}
	addEntry(entries.First)
	for _, sep := range entries.Rest {
		addEntry(sep.Entry)
	}
	return v
}

// keyText returns a key's text and, if it holds unresolved references, how it is written.
func (c *astConverter) keyText(key *setay.DefSetayDictKey) (text, written string) {
	if str, ok := key.AnonymousField1.(*setay.DefSetayString); ok {
		return c.stringText(str)
	}
	return textOf(key.GetAuthority(), c.src), ""
}

func (c *astConverter) valueToValue(val *setay.DefSetayValue) *Value {
	return c.nodeToValue(val.AnonymousField1)
}

// nodeToValue converts what a value or a set key consists of.
func (c *astConverter) nodeToValue(inner setay.ParseNode) *Value {
	src := c.src
	switch node := inner.(type) {
	case *setay.DefSetayNull:
		return &Value{kind: kindNull}
	case *setay.DefSetayTrue:
		return &Value{kind: kindBool, boolVal: true}
	case *setay.DefSetayFalse:
		return &Value{kind: kindBool, boolVal: false}
	case *setay.DefSetayString:
		s, written := c.stringText(node)
		return &Value{kind: kindString, strVal: s, written: written}
	case *setay.DefSetayNumber:
		t := textOf(node.GetAuthority(), src)
		num, err := setayNumber(t)
		if err != nil {
			if c.err == nil {
				c.err = fmt.Errorf("the number %s on line %d is out of range", t, node.Authority.StartedLineNum)
			}
			return &Value{kind: kindNull}
		}
		return num
	case *setay.DefSetayDict:
		return c.dictToValue(node)
	case *setay.DefSetayList:
		return c.listToValue(node)
	case *setay.DefSetaySet:
		return c.setToValue(node)
	case *setay.DefSetayUtcTs:
		s, written := c.stringText(node.Value)
		t, ok := parseTimestamp(s)
		if !ok && written == "" && c.err == nil {
			c.err = fmt.Errorf("the timestamp %q on line %d is not a valid time", s, node.Authority.StartedLineNum)
		}
		return &Value{kind: kindTimestamp, tsVal: t, strVal: s, written: written}
	case *setay.DefSetayVarRef:
		written := textOf(node.GetAuthority(), src)
		if val, ok := c.resolveRef(written); ok {
			return &Value{kind: kindString, strVal: val}
		}
		return &Value{kind: kindVarRef, written: written}
	default:
		return &Value{kind: kindNull}
	}
}

// resolveRef returns the value of a ${VAR} reference, given as written. Without
// --resolve-vars it resolves none, so that writing the output back does not
// replace the references. One that has neither a value nor a fallback stays, too.
func (c *astConverter) resolveRef(ref string) (string, bool) {
	if !c.resolve {
		return "", false
	}
	// The library knows how fallbacks work.
	var v struct{ Ref interface{} }
	if err := setay.Unmarshal([]byte("{ ref = "+ref+"; }"), &v); err != nil {
		return "", false
	}
	s, ok := v.Ref.(string)
	return s, ok
}

func (c *astConverter) listToValue(list *setay.DefSetayList) *Value {
	v := &Value{kind: kindArray}
	if len(list.Elements) == 0 {
		return v
	}
	elements := list.Elements[0]
	add := func(val *setay.DefSetayValue) {
		index := strconv.Itoa(len(v.arrVal))
		v.arrVal = append(v.arrVal, c.at(index, func() *Value { return c.valueToValue(val) }))
	}
	add(elements.First)
	for _, sep := range elements.Rest {
		add(sep.Value)
	}
	return v
}

func (c *astConverter) setToValue(set *setay.DefSetaySet) *Value {
	v := &Value{kind: kindSet}
	switch body := set.Body.AnonymousField1.(type) {
	case *setay.DefSetaySetEntries:
		// collect entries
		for _, entry := range collectSetEntries(body) {
			v.setKeys = append(v.setKeys, c.nodeToValue(entry.Key.AnonymousField1))
		}
	}
	return v
}

func collectSetEntries(entries *setay.DefSetaySetEntries) []*setay.DefSetaySetEntry {
	result := []*setay.DefSetaySetEntry{entries.First}
	for _, e := range entries.Rest {
		result = append(result, e)
	}
	return result
}

// stringText decodes a string. An unresolved ${VAR} stays in the text as it is,
// and written is then the string in setay notation, with its references intact.
func (c *astConverter) stringText(str *setay.DefSetayString) (text, written string) {
	var parts []setay.ParseNode
	switch v := str.AnonymousField1.(type) {
	case *setay.DefSetayDqString:
		for _, p := range v.Content {
			parts = append(parts, p.AnonymousField1)
		}
	case *setay.DefSetaySqString:
		for _, p := range v.Content {
			parts = append(parts, p.AnonymousField1)
		}
	}

	var plain, dq strings.Builder
	add := func(s string) {
		plain.WriteString(s)
		dq.WriteString(escapeDq(s))
	}
	unresolved := false
	for i := 0; i < len(parts); i++ {
		part := textOf(parts[i].GetAuthority(), c.src)
		switch v := parts[i].(type) {
		case *setay.DefSetayVarRef:
			if val, ok := c.resolveRef(part); ok {
				add(val)
				continue
			}
			unresolved = true
			plain.WriteString(part)
			dq.WriteString(part)
		case *setay.DefSetayEscapeSequence:
			if i+1 < len(parts) {
				if r, ok := surrogatePair(part, textOf(parts[i+1].GetAuthority(), c.src)); ok {
					add(string(r))
					i++
					continue
				}
			}
			s, ok := decodeEscape(part)
			if !ok && c.err == nil {
				c.err = fmt.Errorf("the escape %s on line %d is not a valid Unicode character", part, v.Authority.StartedLineNum)
			}
			add(s)
		default:
			add(part)
		}
	}
	if unresolved {
		written = `"` + dq.String() + `"`
	}
	return plain.String(), written
}

// surrogatePair combines two \u escapes, a UTF-16 high surrogate and the low one
// right after it, into the character they stand for.
func surrogatePair(high, low string) (rune, bool) {
	if len(high) != 6 || len(low) != 6 || !strings.HasPrefix(high, `\u`) || !strings.HasPrefix(low, `\u`) {
		return 0, false
	}
	h, errH := strconv.ParseUint(high[2:], 16, 16)
	l, errL := strconv.ParseUint(low[2:], 16, 16)
	if errH != nil || errL != nil {
		return 0, false
	}
	r := utf16.DecodeRune(rune(h), rune(l))
	return r, r != utf8.RuneError
}

// decodeEscape decodes one escape sequence the way the library does. ok is false
// for a code point that is no character: a lone surrogate, or beyond U+10FFFF.
func decodeEscape(esc string) (s string, ok bool) {
	switch esc[1] {
	case 't':
		return "\t", true
	case 'r':
		return "\r", true
	case 'n':
		return "\n", true
	case '0':
		return "\x00", true
	case 'x', 'u', 'U':
		n, err := strconv.ParseUint(esc[2:], 16, 32)
		if err != nil || n > utf8.MaxRune || !utf8.ValidRune(rune(n)) {
			return "", false
		}
		return string(rune(n)), true
	}
	// A backslash and an ASCII symbol: the symbol itself.
	return esc[1:], true
}

func textOf(auth *setay.Authority, src []rune) string {
	start := int(auth.StartedAt)
	end := start + int(auth.Length)
	if end > len(src) {
		end = len(src)
	}
	return string(src[start:end])
}

func parseTimestamp(s string) (time.Time, bool) {
	formats := []string{
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05Z",
		"2006-01-02T15:04:05Z",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02T15:04:05-07:00",
	}
	for _, f := range formats {
		if t, err := time.Parse(f, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// ---- Value utilities ----

// getField accesses a key in a dict or set.
func (v *Value) getField(key string) (*Value, error) {
	switch v.kind {
	case kindDict:
		if val, ok := v.dictVals[key]; ok {
			return val, nil
		}
		return &Value{kind: kindNull}, nil
	case kindSet:
		for _, k := range v.setKeys {
			if setKeyText(k) == key {
				return &Value{kind: kindBool, boolVal: true}, nil
			}
		}
		return &Value{kind: kindBool, boolVal: false}, nil
	case kindNull:
		return &Value{kind: kindNull}, nil
	default:
		return nil, fmt.Errorf("cannot access the field %q of %s", key, v.typeName())
	}
}

// getIndex accesses an element in an array by index.
func (v *Value) getIndex(idx int) (*Value, error) {
	if v.kind != kindArray {
		return nil, fmt.Errorf("cannot index %s with number", v.typeName())
	}
	n := len(v.arrVal)
	if idx < 0 {
		idx = n + idx
	}
	if idx < 0 || idx >= n {
		return &Value{kind: kindNull}, nil
	}
	return v.arrVal[idx], nil
}

// iterate returns all elements of an array, all values of a dict, or all keys of a set.
func (v *Value) iterate() ([]*Value, error) {
	switch v.kind {
	case kindArray:
		return v.arrVal, nil
	case kindDict:
		result := make([]*Value, len(v.dictKeys))
		for i, k := range v.dictKeys {
			result[i] = v.dictVals[k]
		}
		return result, nil
	case kindSet:
		result := make([]*Value, len(v.setKeys))
		for i, k := range v.setKeys {
			result[i] = k
		}
		return result, nil
	default:
		return nil, fmt.Errorf("cannot iterate %s", v.typeName())
	}
}

// keys returns the keys of a dict or set as a sorted or ordered list Value.
func (v *Value) keys(sorted bool) (*Value, error) {
	var arr []*Value
	switch v.kind {
	case kindDict:
		for _, k := range v.dictKeys {
			arr = append(arr, &Value{kind: kindString, strVal: k, written: v.keysWritten[k]})
		}
	case kindSet:
		arr = append(arr, v.setKeys...)
	default:
		return nil, fmt.Errorf("keys requires object or set, got %s", v.typeName())
	}
	if sorted {
		sort.SliceStable(arr, func(i, j int) bool { return setKeyText(arr[i]) < setKeyText(arr[j]) })
	}
	return &Value{kind: kindArray, arrVal: arr}, nil
}

// setKeyText is the text a set key is looked up by: a string's own text, and the
// notation of anything else.
func setKeyText(key *Value) string {
	if key.kind == kindString {
		return key.strVal
	}
	return valueToSetayString(key)
}

// length returns the length of the value.
func (v *Value) length() (int, error) {
	switch v.kind {
	case kindNull:
		return 0, nil
	case kindString:
		return len([]rune(v.strVal)), nil
	case kindArray:
		return len(v.arrVal), nil
	case kindDict:
		return len(v.dictKeys), nil
	case kindSet:
		return len(v.setKeys), nil
	default:
		return 0, fmt.Errorf("cannot get length of %s", v.typeName())
	}
}

// truthy returns the boolean truthiness of the value.
func (v *Value) truthy() bool {
	switch v.kind {
	case kindNull:
		return false
	case kindBool:
		return v.boolVal
	default:
		return true
	}
}

// sortedCopy returns a copy of a dict value with alphabetically sorted keys.
func (v *Value) sortedCopy() *Value {
	c := *v
	switch v.kind {
	case kindArray:
		c.arrVal = make([]*Value, len(v.arrVal))
		for i, item := range v.arrVal {
			c.arrVal[i] = item.sortedCopy()
		}
	case kindDict:
		c.dictKeys = append([]string(nil), v.dictKeys...)
		sort.Strings(c.dictKeys)
		c.dictVals = make(map[string]*Value, len(v.dictVals))
		for k, val := range v.dictVals {
			c.dictVals[k] = val.sortedCopy()
		}
	}
	return &c
}
