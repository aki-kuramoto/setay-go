package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strings"
	"time"
)

// outputOptions controls how values are printed.
type outputOptions struct {
	compact     bool
	rawOutput   bool
	sortKeys    bool
	toJSON      bool
	setAsObject bool // JSON output: render kindSet as {"key":true} instead of ["key"]
	indent      string
	color       bool // emit ANSI color escape sequences
}

// ---- ANSI color helpers ----

const (
	ansiReset  = "\033[0m"
	ansiKey    = "\033[36m" // cyan  — dict/set keys
	ansiStr    = "\033[32m" // green — string values
	ansiNum    = "\033[33m" // yellow — numbers
	ansiKw     = "\033[35m" // magenta — true/false/null/timestamps
)

func colorize(color, s string, useColor bool) string {
	if !useColor {
		return s
	}
	return color + s + ansiReset
}

// ---- setay output ----

func printSetay(v *Value, opts outputOptions) error {
	if opts.sortKeys {
		v = v.sortedCopy()
	}
	var s string
	if opts.compact {
		s = valueToSetayCompact(v, opts.rawOutput, opts.color) + "\n"
	} else {
		s = valueToSetayPretty(v, 0, opts.indent, opts.rawOutput, opts.color)
	}
	_, err := fmt.Print(s)
	return err
}

func valueToSetayString(v *Value) string {
	return valueToSetayCompact(v, false, false)
}

func valueToSetayCompact(v *Value, raw bool, color bool) string {
	switch v.kind {
	case kindNull:
		return colorize(ansiKw, "null", color)
	case kindBool:
		if v.boolVal {
			return colorize(ansiKw, "true", color)
		}
		return colorize(ansiKw, "false", color)
	case kindNumber:
		return colorize(ansiNum, formatNumber(v), color)
	case kindString:
		if raw {
			return colorize(ansiStr, v.strVal, color)
		}
		return colorize(ansiStr, formatString(v), color)
	case kindArray:
		var parts []string
		for _, item := range v.arrVal {
			parts = append(parts, valueToSetayCompact(item, false, color))
		}
		return "[ " + strings.Join(parts, ", ") + " ]"
	case kindDict:
		var parts []string
		for _, k := range v.dictKeys {
			parts = append(parts, colorize(ansiKey, v.formatKey(k), color)+" = "+valueToSetayCompact(v.dictVals[k], false, color))
		}
		return "{ " + strings.Join(parts, "; ") + " }"
	case kindSet:
		var parts []string
		if len(v.setKeys) == 0 {
			return "{=;}"
		}
		for _, k := range v.setKeys {
			parts = append(parts, colorize(ansiKey, valueToSetayString(k), color)+"=;")
		}
		return "{ " + strings.Join(parts, " ") + " }"
	case kindTimestamp:
		return colorize(ansiKw, "UtcTs("+formatString(v)+")", color)
	case kindVarRef:
		return v.written
	}
	return colorize(ansiKw, "null", color)
}

func valueToSetayPretty(v *Value, depth int, indent string, raw bool, color bool) string {
	switch v.kind {
	case kindNull:
		return colorize(ansiKw, "null", color) + "\n"
	case kindBool:
		if v.boolVal {
			return colorize(ansiKw, "true", color) + "\n"
		}
		return colorize(ansiKw, "false", color) + "\n"
	case kindNumber:
		return colorize(ansiNum, formatNumber(v), color) + "\n"
	case kindString:
		if raw {
			return colorize(ansiStr, v.strVal, color) + "\n"
		}
		return colorize(ansiStr, formatString(v), color) + "\n"
	case kindArray:
		if len(v.arrVal) == 0 {
			return "[]\n"
		}
		var sb strings.Builder
		sb.WriteString("[\n")
		for _, item := range v.arrVal {
			sb.WriteString(strings.Repeat(indent, depth+1))
			s := valueToSetayPretty(item, depth+1, indent, false, color)
			sb.WriteString(strings.TrimRight(s, "\n"))
			sb.WriteString(",\n")
		}
		sb.WriteString(strings.Repeat(indent, depth))
		sb.WriteString("]\n")
		return sb.String()
	case kindDict:
		if len(v.dictKeys) == 0 {
			return "{}\n"
		}
		var sb strings.Builder
		sb.WriteString("{\n")
		ind := strings.Repeat(indent, depth+1)
		for i, k := range v.dictKeys {
			sb.WriteString(ind)
			sb.WriteString(colorize(ansiKey, v.formatKey(k), color))
			sb.WriteString(" = ")
			val := v.dictVals[k]
			s := valueToSetayPretty(val, depth+1, indent, false, color)
			sb.WriteString(strings.TrimRight(s, "\n"))
			if i < len(v.dictKeys)-1 {
				sb.WriteString(";")
			}
			sb.WriteString("\n")
		}
		sb.WriteString(strings.Repeat(indent, depth))
		sb.WriteString("}\n")
		return sb.String()
	case kindSet:
		if len(v.setKeys) == 0 {
			return "{=;}\n"
		}
		var sb strings.Builder
		sb.WriteString("{\n")
		ind := strings.Repeat(indent, depth+1)
		for _, k := range v.setKeys {
			sb.WriteString(ind)
			sb.WriteString(colorize(ansiKey, valueToSetayString(k), color))
			sb.WriteString("=;\n")
		}
		sb.WriteString(strings.Repeat(indent, depth))
		sb.WriteString("}\n")
		return sb.String()
	case kindTimestamp:
		return colorize(ansiKw, "UtcTs("+formatString(v)+")", color) + "\n"
	case kindVarRef:
		return v.written + "\n"
	}
	return colorize(ansiKw, "null", color) + "\n"
}

// formatString writes a string value in setay notation.
func formatString(v *Value) string {
	if v.written != "" {
		return v.written
	}
	return quoteString(v.strVal)
}

// formatKey writes one of v's keys in setay notation.
func (v *Value) formatKey(k string) string {
	if written, ok := v.keysWritten[k]; ok {
		return written
	}
	if isUnquotedKey(k) {
		return k
	}
	return quoteString(k)
}

func isUnquotedKey(s string) bool {
	if len(s) == 0 {
		return false
	}
	if !(s[0] >= 'a' && s[0] <= 'z' || s[0] >= 'A' && s[0] <= 'Z' || s[0] == '_') {
		return false
	}
	if s[len(s)-1] == '-' {
		return false
	}
	for _, c := range s[1:] {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// quoteString writes s as a string literal. Double quotes reserve $ { } for
// variable references, so a string with any of them is single-quoted, as Marshal
// does.
func quoteString(s string) string {
	if strings.ContainsAny(s, "${}") {
		return "'" + escapeWith(s, `'\`) + "'"
	}
	return `"` + escapeDq(s) + `"`
}

// escapeDq escapes s for the inside of a double-quoted string.
func escapeDq(s string) string { return escapeWith(s, `"\${}`) }

// escapeWith escapes control characters and the given symbols.
func escapeWith(s, symbols string) string {
	var sb strings.Builder
	for _, r := range s {
		switch {
		case r == '\n':
			sb.WriteString(`\n`)
		case r == '\r':
			sb.WriteString(`\r`)
		case r == '\t':
			sb.WriteString(`\t`)
		case r < 0x20:
			sb.WriteString(fmt.Sprintf(`\x%02X`, r))
		case strings.ContainsRune(symbols, r):
			sb.WriteByte('\\')
			sb.WriteRune(r)
		default:
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

// ---- JSON output ----

func valueToJSON(v *Value, opts outputOptions) ([]byte, error) {
	b, err := valueToJSONBytes(v, opts)
	if err != nil {
		return nil, err
	}
	return b, nil
}

func valueToJSONBytes(v *Value, opts outputOptions) ([]byte, error) {
	raw := valueToJSONInterface(v, opts)
	if opts.compact {
		return json.Marshal(raw)
	}
	return json.MarshalIndent(raw, "", opts.indent)
}

func valueToJSONInterface(v *Value, opts outputOptions) interface{} {
	switch v.kind {
	case kindNull:
		return nil
	case kindBool:
		return v.boolVal
	case kindNumber:
		if v.intVal != nil {
			return v.intVal
		}
		if v.numFloat == math.Trunc(v.numFloat) && math.Abs(v.numFloat) < 1e15 {
			return int64(v.numFloat)
		}
		return v.numFloat
	case kindString:
		return v.strVal
	case kindArray:
		arr := make([]interface{}, len(v.arrVal))
		for i, item := range v.arrVal {
			arr[i] = valueToJSONInterface(item, opts)
		}
		return arr
	case kindDict:
		keys := v.dictKeys
		if opts.sortKeys {
			keys = make([]string, len(v.dictKeys))
			copy(keys, v.dictKeys)
			sort.Strings(keys)
		}
		var obj jsonObject
		for _, k := range keys {
			obj = append(obj, jsonEntry{k, valueToJSONInterface(v.dictVals[k], opts)})
		}
		return obj
	case kindSet:
		if opts.setAsObject {
			// Render set as {"key1": true, "key2": true}
			var obj jsonObject
			seen := make(map[string]bool, len(v.setKeys))
			for _, k := range v.setKeys {
				if text := setKeyText(k); !seen[text] {
					seen[text] = true
					obj = append(obj, jsonEntry{text, true})
				}
			}
			if opts.sortKeys {
				sort.Slice(obj, func(i, j int) bool { return obj[i].key < obj[j].key })
			}
			return obj
		}
		// default: output as array of keys
		arr := make([]interface{}, len(v.setKeys))
		for i, k := range v.setKeys {
			arr[i] = valueToJSONInterface(k, opts)
		}
		return arr
	case kindTimestamp:
		if v.written != "" {
			return v.strVal // holds unresolved references
		}
		return v.tsVal.UTC().Format(time.RFC3339Nano)
	case kindVarRef:
		return v.written
	}
	return nil
}

// jsonObject is a JSON object that keeps the order of its entries.
type jsonObject []jsonEntry

type jsonEntry struct {
	key string
	val interface{}
}

func (o jsonObject) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, e := range o {
		if i > 0 {
			buf.WriteByte(',')
		}
		key, err := json.Marshal(e.key)
		if err != nil {
			return nil, err
		}
		val, err := json.Marshal(e.val)
		if err != nil {
			return nil, err
		}
		buf.Write(key)
		buf.WriteByte(':')
		buf.Write(val)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// jsonToValue converts a JSON string to a *Value.
func jsonToValue(s string) (*Value, error) {
	var raw interface{}
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber() // a float64 would round large integers
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("invalid JSON: %v", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("invalid JSON: unexpected data after the value")
	}
	return interfaceToValue(raw)
}

func interfaceToValue(raw interface{}) (*Value, error) {
	switch v := raw.(type) {
	case bool:
		return &Value{kind: kindBool, boolVal: v}, nil
	case json.Number:
		num, err := decimalValue(v.String())
		if err != nil {
			return nil, fmt.Errorf("invalid JSON: the number %s is out of range", v)
		}
		return num, nil
	case string:
		return &Value{kind: kindString, strVal: v}, nil
	case []interface{}:
		arr := make([]*Value, len(v))
		for i, item := range v {
			val, err := interfaceToValue(item)
			if err != nil {
				return nil, err
			}
			arr[i] = val
		}
		return &Value{kind: kindArray, arrVal: arr}, nil
	case map[string]interface{}:
		result := &Value{kind: kindDict, dictVals: make(map[string]*Value)}
		for k, item := range v {
			val, err := interfaceToValue(item)
			if err != nil {
				return nil, err
			}
			result.dictKeys = append(result.dictKeys, k)
			result.dictVals[k] = val
		}
		sort.Strings(result.dictKeys) // stable order
		return result, nil
	}
	return &Value{kind: kindNull}, nil
}

// Ensure os is imported for env builtin
var _ = os.Environ
