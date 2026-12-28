package setay

import (
	"fmt"
	"math"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aki-kuramoto/setay-go/internal/atomicfile"
	"github.com/aki-kuramoto/setay-go/internal/inputlimits"
)

// toTimer is the interface implemented by types that can convert themselves
// to a time.Time. All wantai timestamp types (UtcNanoTs, UtcMilliTs, etc.)
// implement this interface.
type toTimer interface {
	ToTime() time.Time
}

var toTimerType = reflect.TypeOf((*toTimer)(nil)).Elem()

// Marshal returns the setay encoding of v.
// v must be a struct, a Dict, a map[string]T, or a pointer to one of those.
//
// The keys of dicts and the elements of sets are sorted unless an option says
// otherwise; see SortedOrder, InsertionOrder, and Unordered.
func Marshal(v interface{}, opts ...MarshalOption) ([]byte, error) {
	return MarshalIndent(v, "\t", opts...)
}

// MarshalIndent returns the setay encoding of v with the specified indent string.
func MarshalIndent(v interface{}, indent string, opts ...MarshalOption) ([]byte, error) {
	m := &marshaler{indent: indent}
	for _, opt := range opts {
		opt(m)
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Ptr {
		var ok bool
		if rv, ok = m.deref(rv); !ok {
			if m.err != nil {
				return nil, m.err
			}
			return nil, fmt.Errorf("setay: cannot marshal a nil pointer (a document is always a dict)")
		}
	}
	if rv.Kind() != reflect.Struct && rv.Kind() != reflect.Map {
		return nil, fmt.Errorf("setay: cannot marshal %s (must be struct or map)", rv.Kind())
	}
	if rv.Kind() == reflect.Map && rv.Type().Elem() == reflect.TypeOf(struct{}{}) {
		return nil, fmt.Errorf("setay: cannot marshal map[%s]struct{} as top-level document (sets must appear as field values)", rv.Type().Key())
	}
	m.marshalTopLevel(rv)
	if m.err != nil {
		return nil, m.err
	}
	out := m.out.String()
	if m.maxLevel > inputlimits.SafeNesting {
		// How deep is too deep depends on what is nested in what, so ask the parser.
		if _, err := Parse(out); err != nil {
			return nil, tooDeep()
		}
	}
	return []byte(out), nil
}

// MarshalFile marshals v and writes it to a file. A new file is created with
// permissions 0644 (before umask); an existing file keeps its own. See
// MarshalFilePerm for how the file is replaced.
func MarshalFile(filename string, v interface{}, opts ...MarshalOption) error {
	return MarshalFilePerm(filename, v, 0644, opts...)
}

// MarshalFilePerm is MarshalFile with the permissions a new file is created
// with (before umask). As with os.WriteFile, an existing file keeps its own.
//
// The content goes to a temporary file in the same directory, which then
// replaces filename, so a failure partway leaves the old content as it was. A
// symbolic link is followed. What cannot be replaced that way -- something other
// than a regular file, a link to nothing, or a directory that refuses new files
// -- is written in place instead.
func MarshalFilePerm(filename string, v interface{}, perm os.FileMode, opts ...MarshalOption) error {
	data, err := Marshal(v, opts...)
	if err != nil {
		return err
	}
	return atomicfile.Write(filename, data, perm)
}

type marshaler struct {
	out    strings.Builder
	indent string
	order  keyOrder
	err    error // the first value found that setay cannot represent

	level    int // how many dicts, lists and sets are open
	maxLevel int // the most there have been
}

// enter opens a dict, list, or set. It returns false once there is an error or
// the value is nested deeper than any document the parser reads, as a value that
// contains itself would be.
func (m *marshaler) enter() bool {
	if m.err != nil {
		return false
	}
	if m.level >= impossibleNesting {
		m.fail(tooDeep())
		return false
	}
	m.level++
	if m.level > m.maxLevel {
		m.maxLevel = m.level
	}
	return true
}

func (m *marshaler) leave() { m.level-- }

func tooDeep() error {
	return fmt.Errorf("setay: cannot marshal a value nested too deep for the parser to read back: %w", ErrDepthLimitExceeded)
}

// fail records the first error; the output is discarded once there is one.
func (m *marshaler) fail(err error) {
	if m.err == nil {
		m.err = err
	}
}

// checkCount fails when a value has more items than the parser reads back.
func (m *marshaler) checkCount(what string, n, limit int) bool {
	if n <= limit {
		return true
	}
	m.fail(fmt.Errorf("setay: cannot marshal a %s with %d items (the parser reads at most %d): %w", what, n, limit, ErrRepeatLimitExceeded))
	return false
}

func (m *marshaler) marshalTopLevel(v reflect.Value) {
	if !m.enter() {
		return
	}
	defer m.leave()
	m.out.WriteString("{\n")
	m.marshalDictBody(v, 1)
	m.out.WriteString("}\n")
}

func (m *marshaler) marshalDictBody(v reflect.Value, depth int) {
	if v.Type() == dictType {
		d := v.Interface().(Dict)
		m.marshalDictEntries(&d, depth)
		return
	}
	switch v.Kind() {
	case reflect.Struct:
		m.marshalStructFields(v, depth)
	case reflect.Map:
		m.marshalMapFields(v, depth)
	}
}

func (m *marshaler) marshalDictEntries(d *Dict, depth int) {
	if !m.checkCount("dict", d.Len(), maxContainerItems) {
		return
	}
	for _, key := range m.dictKeys(d) {
		// By way of a pointer, so that nil is an interface holding nothing rather
		// than an invalid reflect.Value.
		value := d.values[key]
		m.writeIndent(depth)
		m.writeKey(key)
		m.marshalFieldValue(reflect.ValueOf(&value).Elem(), depth)
		m.out.WriteString(";\n")
	}
}

func (m *marshaler) marshalStructFields(v reflect.Value, depth int) {
	t := v.Type()
	written := make(map[string]string)
	first := true
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}
		opts := parseTag(field)
		if opts.skip {
			continue
		}
		fv := v.Field(i)
		if opts.omitempty && isZeroValue(fv) {
			continue
		}

		if other, ok := written[opts.name]; ok {
			m.fail(fmt.Errorf("setay: fields %s and %s of %s have the same key %q", other, field.Name, t, opts.name))
			return
		}
		written[opts.name] = field.Name

		if !first {
			// Previous entry already ended with ";\n"
		}
		first = false

		m.writeIndent(depth)
		m.writeKey(opts.name)
		m.marshalFieldValue(fv, depth)
		m.out.WriteString(";\n")
	}
}

func (m *marshaler) marshalMapFields(v reflect.Value, depth int) {
	if !m.checkCount("dict", v.Len(), maxContainerItems) {
		return
	}
	written := make(map[string]bool, v.Len())
	for _, key := range m.mapKeys(v) {
		text, err := mapKeyText(key)
		if err != nil {
			m.fail(err)
			return
		}
		if written[text] {
			m.fail(fmt.Errorf("setay: two keys of a %s are both written as %q", v.Type(), text))
			return
		}
		written[text] = true
		m.writeIndent(depth)
		m.writeKey(text)
		m.marshalFieldValue(v.MapIndex(key), depth)
		m.out.WriteString(";\n")
	}
}

// mapKeyText returns the dict key text for a map key, in the form setMapKey
// reads back. It goes by the kind rather than by fmt's %v, because a String
// method may produce text that does not lead back to the value.
func mapKeyText(key reflect.Value) (string, error) {
	for key.Kind() == reflect.Interface {
		if key.IsNil() {
			return "", fmt.Errorf("setay: cannot marshal a nil map key")
		}
		key = key.Elem()
	}
	if t, ok := key.Interface().(time.Time); ok {
		return formatTime(t, timeLayout)
	}
	if tt, ok := key.Interface().(toTimer); ok {
		return formatTime(tt.ToTime(), time.RFC3339Nano)
	}
	switch key.Kind() {
	case reflect.String:
		return key.String(), nil
	case reflect.Bool:
		return strconv.FormatBool(key.Bool()), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(key.Int(), 10), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return strconv.FormatUint(key.Uint(), 10), nil
	case reflect.Float32, reflect.Float64:
		f := key.Float()
		if math.IsInf(f, 0) || math.IsNaN(f) {
			return "", errNotFinite(f)
		}
		return strconv.FormatFloat(f, 'g', -1, key.Type().Bits()), nil
	}
	return "", fmt.Errorf("setay: cannot marshal map key of type %s", key.Type())
}

// timeLayout writes the fraction of a second only when there is one.
const timeLayout = "2006-01-02 15:04:05.999999999"

// formatTime returns t in UTC, or an error for a year that does not take four
// digits, since a timestamp is not readable with any other number of them.
func formatTime(t time.Time, layout string) (string, error) {
	t = t.UTC()
	if y := t.Year(); y < 0 || y > 9999 {
		return "", fmt.Errorf("setay: cannot marshal a time in year %d", y)
	}
	return t.Format(layout), nil
}

// writeTime writes the text inside UtcTs("...").
func (m *marshaler) writeTime(t time.Time) {
	text, err := formatTime(t, timeLayout)
	if err != nil {
		m.fail(err)
		return
	}
	m.out.WriteString(text)
}

// formatFloat returns the literal for f. setay has no notation for an infinity
// or NaN, so those are errors.
func formatFloat(f float64) (string, error) {
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return "", errNotFinite(f)
	}
	if f == math.Trunc(f) {
		// Integer-valued float: emit as "N.0"
		return fmt.Sprintf("%.1f", f), nil
	}
	return fmt.Sprintf("%g", f), nil
}

func errNotFinite(f float64) error {
	return fmt.Errorf("setay: cannot marshal %v (setay has no notation for it)", f)
}

// deref follows interfaces and pointers to the value they hold. It returns false
// at a nil one, which stands for null.
func (m *marshaler) deref(v reflect.Value) (reflect.Value, bool) {
	for n := 0; v.Kind() == reflect.Interface || v.Kind() == reflect.Ptr; n++ {
		if v.IsNil() {
			return v, false
		}
		if n > MaxParseDepth {
			m.fail(fmt.Errorf("setay: cannot marshal a pointer that leads to itself"))
			return v, false
		}
		v = v.Elem()
	}
	return v, true
}

// isNilContainer reports whether v is a nil slice or map, which is null rather
// than empty.
func isNilContainer(v reflect.Value) bool {
	return (v.Kind() == reflect.Slice || v.Kind() == reflect.Map) && v.IsNil()
}

// checkSetKey fails for a key that a set cannot hold or that could not be read
// back as the same key, as a pointer could not.
func (m *marshaler) checkSetKey(key reflect.Value) bool {
	if key.Kind() == reflect.Interface {
		if key.IsNil() {
			return true // null
		}
		key = key.Elem()
	}
	t := key.Type()
	switch {
	case t == reflect.TypeOf(time.Time{}) || t.Implements(toTimerType) && key.Kind() != reflect.Ptr:
		return true
	case key.Kind() == reflect.Ptr || key.Kind() == reflect.Struct || key.Kind() == reflect.Array:
		m.fail(fmt.Errorf("setay: cannot marshal set key of type %s", t))
		return false
	}
	return true
}

func (m *marshaler) marshalFieldValue(v reflect.Value, depth int) {
	v, ok := m.deref(v)
	if !ok || isNilContainer(v) {
		m.out.WriteString(" = null")
		return
	}

	// Check for time.Time
	if v.Type().String() == "time.Time" {
		t := v.Interface().(time.Time)
		m.out.WriteString(" = UtcTs(\"")
		m.writeTime(t)
		m.out.WriteString("\")")
		return
	}

	// Check for wantai timestamp types (types implementing ToTime() time.Time)
	if tt, ok := v.Interface().(toTimer); ok {
		t := tt.ToTime()
		m.out.WriteString(" = UtcTs(\"")
		m.writeTime(t)
		m.out.WriteString("\")")
		return
	}

	switch v.Kind() {
	case reflect.String:
		m.out.WriteString(" = ")
		m.writeString(v.String())
	case reflect.Bool:
		if v.Bool() {
			m.out.WriteString(" = true")
		} else {
			m.out.WriteString(" = false")
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		m.out.WriteString(fmt.Sprintf(" = %d", v.Int()))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		m.out.WriteString(fmt.Sprintf(" = %d", v.Uint()))
	case reflect.Float32, reflect.Float64:
		f, err := formatFloat(v.Float())
		if err != nil {
			m.fail(err)
			return
		}
		m.out.WriteString(" = " + f)
	case reflect.Slice, reflect.Array:
		m.marshalSlice(v, depth)
	case reflect.Struct:
		m.marshalNestedDict(v, depth)
	case reflect.Map:
		if v.Type().Elem() == reflect.TypeOf(struct{}{}) {
			m.marshalNestedSet(v, depth)
		} else {
			m.marshalNestedDict(v, depth)
		}
	default:
		m.fail(fmt.Errorf("setay: cannot marshal a value of type %s", v.Type()))
	}
}

func (m *marshaler) marshalSlice(v reflect.Value, depth int) {
	if v.Len() == 0 {
		m.out.WriteString(" = []")
		return
	}

	// Decide single-line vs multi-line
	allSimple := true
	for i := 0; i < v.Len(); i++ {
		elem, _ := m.deref(v.Index(i))
		k := elem.Kind()
		if k == reflect.Struct || k == reflect.Map || k == reflect.Slice || k == reflect.Array {
			if elem.Type().String() != "time.Time" {
				allSimple = false
				break
			}
		}
	}

	if allSimple && v.Len() <= 10 {
		// Try single-line
		m.out.WriteString(" = ")
		m.marshalSliceWithoutEquals(v, depth, true)
	} else {
		m.out.WriteString(" =\n")
		m.writeIndent(depth)
		m.marshalSliceWithoutEquals(v, depth, false)
	}
}

func (m *marshaler) marshalSliceWithoutEquals(v reflect.Value, depth int, allSimple bool) {
	if !m.enter() {
		return
	}
	defer m.leave()
	if v.Len() == 0 {
		m.out.WriteString("[]")
		return
	}
	if !m.checkCount("list", v.Len(), maxContainerItems) {
		return
	}
	if allSimple && v.Len() <= 10 {
		// Try single-line
		m.out.WriteString("[ ")
		for i := 0; i < v.Len(); i++ {
			if i > 0 {
				m.out.WriteString(", ")
			}
			m.marshalInlineValue(v.Index(i), depth)
		}
		m.out.WriteString(" ]")
	} else {
		m.out.WriteString("[\n")
		for i := 0; i < v.Len(); i++ {
			m.writeIndent(depth + 1)
			m.marshalInlineValue(v.Index(i), depth+1)
			m.out.WriteString(",\n")
		}
		m.writeIndent(depth)
		m.out.WriteByte(']')
	}
}

func (m *marshaler) marshalNestedDict(v reflect.Value, depth int) {
	m.out.WriteString(" =\n")
	m.writeIndent(depth)
	m.marshalBlockWithoutEquals(v, depth)
}

func (m *marshaler) marshalNestedSet(v reflect.Value, depth int) {
	if v.Len() == 0 {
		m.out.WriteString(" = {=;}")
		return
	}
	m.out.WriteString(" =\n")
	m.writeIndent(depth)
	m.marshalSetBlockWithoutEquals(v, depth)
}

func (m *marshaler) marshalSetBlockWithoutEquals(v reflect.Value, depth int) {
	if !m.enter() {
		return
	}
	defer m.leave()
	if v.Len() == 0 {
		m.out.WriteString("{=;}")
		return
	}
	if !m.checkCount("set", v.Len(), maxContainerItems) {
		return
	}
	m.out.WriteString("{\n")
	for _, key := range m.mapKeys(v) {
		if !m.checkSetKey(key) {
			return
		}
		m.writeIndent(depth + 1)
		m.marshalInlineValue(key, depth+1)
		m.out.WriteString("=;\n")
	}
	m.writeIndent(depth)
	m.out.WriteByte('}')
}

func (m *marshaler) marshalBlockWithoutEquals(v reflect.Value, depth int) {
	if !m.enter() {
		return
	}
	defer m.leave()
	m.out.WriteString("{\n")
	m.marshalDictBody(v, depth+1)
	m.writeIndent(depth)
	m.out.WriteByte('}')
}

func (m *marshaler) marshalInlineValue(v reflect.Value, depth int) {
	v, ok := m.deref(v)
	if !ok || isNilContainer(v) {
		m.out.WriteString("null")
		return
	}

	if v.Type().String() == "time.Time" {
		t := v.Interface().(time.Time)
		m.out.WriteString("UtcTs(\"")
		m.writeTime(t)
		m.out.WriteString("\")")
		return
	}

	// Check for wantai timestamp types (types implementing ToTime() time.Time)
	if tt, ok := v.Interface().(toTimer); ok {
		t := tt.ToTime()
		m.out.WriteString("UtcTs(\"")
		m.writeTime(t)
		m.out.WriteString("\")")
		return
	}

	switch v.Kind() {
	case reflect.String:
		m.writeString(v.String())
	case reflect.Bool:
		if v.Bool() {
			m.out.WriteString("true")
		} else {
			m.out.WriteString("false")
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		m.out.WriteString(fmt.Sprintf("%d", v.Int()))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		m.out.WriteString(fmt.Sprintf("%d", v.Uint()))
	case reflect.Float32, reflect.Float64:
		f, err := formatFloat(v.Float())
		if err != nil {
			m.fail(err)
			return
		}
		m.out.WriteString(f)
	case reflect.Struct:
		m.marshalBlockWithoutEquals(v, depth)
	case reflect.Map:
		if v.Type().Elem() == reflect.TypeOf(struct{}{}) {
			m.marshalSetBlockWithoutEquals(v, depth)
		} else {
			m.marshalBlockWithoutEquals(v, depth)
		}
	case reflect.Slice, reflect.Array:
		// Re-evaluate allSimple for inner slice
		allSimple := true
		for i := 0; i < v.Len(); i++ {
			elem, _ := m.deref(v.Index(i))
			k := elem.Kind()
			if k == reflect.Struct || k == reflect.Map || k == reflect.Slice || k == reflect.Array {
				if elem.Type().String() != "time.Time" {
					allSimple = false
					break
				}
			}
		}
		m.marshalSliceWithoutEquals(v, depth, allSimple)
	default:
		m.fail(fmt.Errorf("setay: cannot marshal a value of type %s", v.Type()))
	}
}

// writeKey writes a dict key. Uses an unquoted key if valid, otherwise quoted.
func (m *marshaler) writeKey(key string) {
	if isValidUnquotedKey(key) {
		if !m.checkCount("key", len(key), maxStringItems) {
			return
		}
		m.out.WriteString(key)
	} else {
		m.writeString(key)
	}
}

// isValidUnquotedKey checks if a string can be used as an unquoted key.
func isValidUnquotedKey(s string) bool {
	if len(s) == 0 {
		return false
	}
	// First char: [a-zA-Z_]
	if !isAlpha(s[0]) && s[0] != '_' {
		return false
	}
	// Last char: [a-zA-Z0-9_] (no hyphen)
	if len(s) > 1 {
		last := s[len(s)-1]
		if !isAlpha(last) && !isDigit(last) && last != '_' {
			return false
		}
	}
	// Middle chars: [a-zA-Z0-9_-]
	for i := 1; i < len(s)-1; i++ {
		c := s[i]
		if !isAlpha(c) && !isDigit(c) && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func isAlpha(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }
func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// writeString writes a single-quoted setay string. SQ is setay's stable,
// non-interpolating string form: only ' and \ (and control characters) are
// escaped, and every other byte -- including " $ { } -- is written literally.
// This is why Marshal uses it: a double-quoted string would have to either write
// $ { } bare (invalid, since DQ reserves them for interpolation) or escape every
// symbol defensively (bare symbols may gain meaning in a future version). SQ has
// neither problem, and it round-trips values that literally contain ${...}.
func (m *marshaler) writeString(s string) {
	if !utf8.ValidString(s) {
		m.fail(fmt.Errorf("setay: cannot marshal a string that is not valid UTF-8: %.40q", s))
		return
	}
	// An escape is one item to the parser, just like an unescaped character.
	if n := utf8.RuneCountInString(s); !m.checkCount("string", n, maxStringItems) {
		return
	}
	m.out.WriteByte('\'')
	for _, r := range s {
		switch r {
		case '\'':
			m.out.WriteString(`\'`)
		case '\\':
			m.out.WriteString(`\\`)
		case '\n':
			m.out.WriteString(`\n`)
		case '\r':
			m.out.WriteString(`\r`)
		case '\t':
			m.out.WriteString(`\t`)
		case '\x00':
			m.out.WriteString(`\0`)
		default:
			if r < 0x20 {
				m.out.WriteString(fmt.Sprintf(`\x%02X`, r))
			} else {
				m.out.WriteRune(r)
			}
		}
	}
	m.out.WriteByte('\'')
}

func (m *marshaler) writeIndent(depth int) {
	for i := 0; i < depth; i++ {
		m.out.WriteString(m.indent)
	}
}
