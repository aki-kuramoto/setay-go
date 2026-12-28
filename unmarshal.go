package setay

import (
	"fmt"
	"math"
	"math/big"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// Unmarshal parses setay-encoded data and stores the result in the value pointed
// to by v. By default an unknown dict key (one with no matching struct field) is
// ignored, like encoding/json. Pass DisallowUnknownFields to have every unknown
// key reported together as an *UnknownFieldsError instead.
//
// A key given twice in the same dict is an error wrapping *DuplicateKeysError, as
// is one that means the same struct field or map key as another.
func Unmarshal(data []byte, v interface{}, opts ...UnmarshalOption) error {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Ptr || rv.IsNil() {
		return fmt.Errorf("setay: Unmarshal requires a non-nil pointer")
	}

	var o unmarshalOpts
	for _, opt := range opts {
		opt(&o)
	}

	source := string(data)
	if err := checkUTF8(source); err != nil {
		return fmt.Errorf("setay: %w", err)
	}
	doc, err := Parse(source)
	if err != nil {
		return fmt.Errorf("setay: %w", improveParseError(source, err))
	}

	// Verify all input consumed
	runes := []rune(source)
	start := int(doc.Authority.StartedAt)
	length := int(doc.Authority.Length)
	if start+length != len(runes) {
		return fmt.Errorf("setay: parse incomplete (consumed %d of %d characters)", start+length, len(runes))
	}

	if err := checkDuplicateKeys(runes, doc.Dict); err != nil {
		return fmt.Errorf("setay: %w", err)
	}

	u := &unmarshaler{source: runes, disallowUnknownFields: o.disallowUnknownFields}
	if err := u.unmarshalDict(doc.Dict, rv.Elem()); err != nil {
		return err
	}
	if err := u.duplicatesError(); err != nil {
		return fmt.Errorf("setay: %w", err)
	}
	if len(u.unknown) > 0 {
		return &UnknownFieldsError{Keys: u.unknown}
	}
	return nil
}

// UnmarshalFile reads a setay file and parses it into v. It accepts the same
// options as Unmarshal.
func UnmarshalFile(filename string, v interface{}, opts ...UnmarshalOption) error {
	data, err := os.ReadFile(filename)
	if err != nil {
		return err
	}
	return Unmarshal(data, v, opts...)
}

// UnmarshalOption configures an Unmarshal (or UnmarshalFile) call.
type UnmarshalOption func(*unmarshalOpts)

type unmarshalOpts struct {
	disallowUnknownFields bool
}

// DisallowUnknownFields makes Unmarshal report any dict key that does not map to
// a struct field, instead of silently ignoring it (the default, matching
// encoding/json). All such keys across the whole document are collected and
// returned together as an *UnknownFieldsError.
//
// This only concerns struct targets: a map target (e.g. map[string]any) has no
// notion of an unknown key, so the option has no effect there.
func DisallowUnknownFields() UnmarshalOption {
	return func(o *unmarshalOpts) { o.disallowUnknownFields = true }
}

// UnknownFieldsError reports dict keys that did not map to any struct field when
// Unmarshal was called with DisallowUnknownFields. Keys holds dotted paths from
// the document root (e.g. "server.tls.foo"), in the order they appear in the
// document.
type UnknownFieldsError struct {
	Keys []string
}

func (e *UnknownFieldsError) Error() string {
	if len(e.Keys) == 1 {
		return fmt.Sprintf("setay: unknown field %q", e.Keys[0])
	}
	return fmt.Sprintf("setay: %d unknown fields: %s", len(e.Keys), strings.Join(e.Keys, ", "))
}

type unmarshaler struct {
	source []rune

	// disallowUnknownFields, when set, collects (rather than ignores) dict keys
	// with no matching struct field. unknown holds their dotted paths; path is
	// the stack of segments for the container currently being decoded.
	disallowUnknownFields bool
	unknown               []string
	path                  []string

	// duplicates collects the keys that repeat an earlier one of the same dict.
	duplicates []DuplicateKey
}

func (u *unmarshaler) pushPath(seg string) { u.path = append(u.path, seg) }
func (u *unmarshaler) popPath()            { u.path = u.path[:len(u.path)-1] }

// recordUnknown notes a dict key that matched no struct field, as a dotted path
// from the document root.
func (u *unmarshaler) recordUnknown(key string) {
	u.unknown = append(u.unknown, u.pathOf(key))
}

// pathOf returns the dotted path of a key in the container currently being decoded.
func (u *unmarshaler) pathOf(key string) string {
	if len(u.path) == 0 {
		return key
	}
	return strings.Join(u.path, ".") + "." + key
}

// textOf extracts the source text for a node.
func (u *unmarshaler) textOf(auth *Authority) string {
	start := int(auth.StartedAt)
	end := start + int(auth.Length)
	if end > len(u.source) {
		end = len(u.source)
	}
	return string(u.source[start:end])
}

// unmarshalDict populates a struct or map from a SetayDict node.
func (u *unmarshaler) unmarshalDict(dict *DefSetayDict, target reflect.Value) error {
	// Unwrap pointer
	for target.Kind() == reflect.Ptr {
		if target.IsNil() {
			target.Set(reflect.New(target.Type().Elem()))
		}
		target = target.Elem()
	}

	if target.Kind() == reflect.Map {
		return u.unmarshalDictToMap(dict, target)
	}
	if target.Type() == dictType {
		return u.unmarshalDictToDict(dict, target.Addr().Interface().(*Dict))
	}
	if target.Kind() == reflect.Struct {
		return u.unmarshalDictToStruct(dict, target)
	}
	if target.Kind() == reflect.Interface {
		d := new(Dict)
		if !reflect.TypeOf(d).AssignableTo(target.Type()) {
			return fmt.Errorf("setay: cannot unmarshal dict into %s", target.Type())
		}
		if err := u.unmarshalDictToDict(dict, d); err != nil {
			return err
		}
		target.Set(reflect.ValueOf(d))
		return nil
	}

	return fmt.Errorf("setay: cannot unmarshal dict into %s", target.Type())
}

// unmarshalDictToDict sets the entries in d. Like a map, d keeps its other keys.
func (u *unmarshaler) unmarshalDictToDict(dict *DefSetayDict, d *Dict) error {
	seen := make(map[string]*DefSetayDictEntry)
	for _, entry := range dictEntries(dict) {
		key := u.extractKeyText(entry.Key)
		if first, ok := seen[key]; ok {
			u.recordDuplicate(entry, key, first, key)
			continue
		}
		seen[key] = entry

		var value interface{} = true // a flag entry
		if !entryIsFlag(entry) {
			value = nil
			u.pushPath(key)
			err := u.unmarshalValue(entryValue(entry), reflect.ValueOf(&value).Elem())
			u.popPath()
			if err != nil {
				return err
			}
		}
		d.Set(key, value)
	}
	return nil
}

func (u *unmarshaler) unmarshalDictToStruct(dict *DefSetayDict, target reflect.Value) error {
	fieldMap := buildFieldMap(target.Type())
	seen := make(map[int]*DefSetayDictEntry)
	for _, entry := range dictEntries(dict) {
		if err := u.setStructField(entry, target, fieldMap, seen); err != nil {
			return err
		}
	}
	return nil
}

func (u *unmarshaler) unmarshalDictToMap(dict *DefSetayDict, target reflect.Value) error {
	if target.IsNil() {
		target.Set(reflect.MakeMap(target.Type()))
	}

	valType := target.Type().Elem()
	seen := make(map[interface{}]*DefSetayDictEntry)
	for _, entry := range dictEntries(dict) {
		if err := u.setMapEntry(entry, target, valType, seen); err != nil {
			return err
		}
	}
	return nil
}

// buildFieldMap creates a mapping from setay key name → struct field index.
func buildFieldMap(t reflect.Type) map[string]int {
	m := make(map[string]int)
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}
		opts := parseTag(field)
		if opts.skip {
			continue
		}
		m[opts.name] = i
		// Also map lowercase field name for case-insensitive fallback
		lower := strings.ToLower(field.Name)
		if _, exists := m[lower]; !exists {
			m[lower] = i
		}
	}
	return m
}

// setStructField decodes one dict entry into the field it names. seen holds the
// entry each field of this dict was set from.
func (u *unmarshaler) setStructField(entry *DefSetayDictEntry, target reflect.Value, fieldMap map[string]int, seen map[int]*DefSetayDictEntry) error {
	keyText := u.extractKeyText(entry.Key)

	idx, ok := fieldMap[keyText]
	if !ok {
		// Try case-insensitive
		idx, ok = fieldMap[strings.ToLower(keyText)]
	}
	if !ok {
		// Unknown field. By default it is ignored (like encoding/json); with
		// DisallowUnknownFields its path is recorded and collection continues so
		// that every unknown key is reported, not just the first.
		if u.disallowUnknownFields {
			u.recordUnknown(keyText)
		}
		return nil
	}

	if first, ok := seen[idx]; ok {
		u.recordDuplicate(entry, keyText, first, u.extractKeyText(first.Key))
		return nil
	}
	seen[idx] = entry

	fieldVal := target.Field(idx)
	if entryIsFlag(entry) {
		// A flag entry denotes true. Into a bool field it sets true; into a
		// non-bool field setBool reports an error. (An absent key leaves the
		// field at its zero value, i.e. false — so present/absent map to
		// true/false without anything to do here for the absent case.)
		return u.setBool(fieldVal, true)
	}
	u.pushPath(keyText)
	err := u.unmarshalValue(entryValue(entry), fieldVal)
	u.popPath()
	return err
}

// setMapEntry decodes one dict entry into the map. seen holds the entry each map
// key of this dict was set from.
func (u *unmarshaler) setMapEntry(entry *DefSetayDictEntry, target reflect.Value, valType reflect.Type, seen map[interface{}]*DefSetayDictEntry) error {
	keyText := u.extractKeyText(entry.Key)

	key := reflect.New(target.Type().Key()).Elem()
	if err := u.setMapKey(key, keyText); err != nil {
		return err
	}

	if first, ok := seen[key.Interface()]; ok {
		u.recordDuplicate(entry, keyText, first, u.extractKeyText(first.Key))
		return nil
	}
	seen[key.Interface()] = entry

	val := reflect.New(valType).Elem()
	if entryIsFlag(entry) {
		// A flag entry denotes true; into map[K]bool or map[K]any this sets true,
		// into a map with another value type setBool reports an error.
		if err := u.setBool(val, true); err != nil {
			return err
		}
	} else {
		u.pushPath(keyText)
		err := u.unmarshalValue(entryValue(entry), val)
		u.popPath()
		if err != nil {
			return err
		}
	}
	target.SetMapIndex(key, val)
	return nil
}

// setMapKey converts a dict key's text to the map's key type. A dict key is
// always text, so this is the reverse of what Marshal does in mapKeyText.
func (u *unmarshaler) setMapKey(key reflect.Value, text string) error {
	t := key.Type()
	if t == reflect.TypeOf(time.Time{}) || t.Implements(toTimerType) {
		if err := u.setTime(text, key); err != nil {
			return fmt.Errorf("setay: dict key %q: %w", text, err)
		}
		return nil
	}

	switch key.Kind() {
	case reflect.String:
		key.SetString(text)
		return nil
	case reflect.Interface:
		if t.NumMethod() == 0 {
			key.Set(reflect.ValueOf(text))
			return nil
		}
	case reflect.Bool:
		switch text {
		case "true", "false":
			key.SetBool(text == "true")
			return nil
		}
		return fmt.Errorf("setay: dict key %q is not a bool", text)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64:
		if err := u.setNumber(key, text); err != nil {
			return fmt.Errorf("setay: dict key %q: %w", text, err)
		}
		return nil
	}
	return fmt.Errorf("setay: cannot use %s as a map key type for a dict", t)
}

// extractKeyText gets the key as a plain string.
// Variable resolution errors inside a DQ string key are silently ignored and "" is
// returned. Keys are ordinarily plain literals, so this is acceptable — however, an
// entry whose key contains an undefined variable will be silently skipped.
func (u *unmarshaler) extractKeyText(key *DefSetayDictKey) string {
	inner := key.AnonymousField1
	switch v := inner.(type) {
	case *DefSetayUnquotedKey:
		return u.textOf(v.GetAuthority())
	case *DefSetayString:
		// Ignore variable resolution errors in string keys — keys are ordinarily literals.
		s, _ := u.decodeString(v)
		return s
	default:
		return u.textOf(key.GetAuthority())
	}
}

// unmarshalValue converts a SetayValue node into a Go reflect.Value.
func (u *unmarshaler) unmarshalValue(val *DefSetayValue, target reflect.Value) error {
	// null makes a pointer nil rather than something for it to point at.
	if _, ok := val.AnonymousField1.(*DefSetayNull); ok {
		return u.setNull(target)
	}

	// Unwrap pointer: allocate if nil
	for target.Kind() == reflect.Ptr {
		if target.IsNil() {
			target.Set(reflect.New(target.Type().Elem()))
		}
		target = target.Elem()
	}

	inner := val.AnonymousField1

	switch v := inner.(type) {
	case *DefSetayVarRef:
		// Resolve the variable and coerce the result to the target type.
		resolved, err := u.resolveVarRef(v)
		if err != nil {
			return err
		}
		return u.setFromString(target, resolved)
	case *DefSetayNull:
		return u.setNull(target)
	case *DefSetayTrue:
		return u.setBool(target, true)
	case *DefSetayFalse:
		return u.setBool(target, false)
	case *DefSetayString:
		s, err := u.decodeString(v)
		if err != nil {
			return err
		}
		return u.setString(target, s)
	case *DefSetayNumber:
		numText := u.textOf(v.GetAuthority())
		return u.setNumber(target, numText)
	case *DefSetaySet:
		return u.unmarshalSet(v, target)
	case *DefSetayDict:
		return u.unmarshalDict(v, target)
	case *DefSetayList:
		return u.unmarshalList(v, target)
	case *DefSetayUtcTs:
		return u.setUtcTs(v, target)
	default:
		return fmt.Errorf("setay: unsupported value type")
	}
}

func (u *unmarshaler) setNull(target reflect.Value) error {
	switch target.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Slice, reflect.Map:
		target.Set(reflect.Zero(target.Type()))
	default:
		target.Set(reflect.Zero(target.Type()))
	}
	return nil
}

func (u *unmarshaler) setBool(target reflect.Value, b bool) error {
	switch target.Kind() {
	case reflect.Bool:
		target.SetBool(b)
	case reflect.Interface:
		target.Set(reflect.ValueOf(b))
	default:
		return fmt.Errorf("setay: cannot set bool into %s", target.Type())
	}
	return nil
}

func (u *unmarshaler) setString(target reflect.Value, s string) error {
	switch target.Kind() {
	case reflect.String:
		target.SetString(s)
	case reflect.Interface:
		target.Set(reflect.ValueOf(s))
	default:
		return fmt.Errorf("setay: cannot set string into %s", target.Type())
	}
	return nil
}

func (u *unmarshaler) setNumber(target reflect.Value, text string) error {
	text = strings.TrimSpace(text)

	switch target.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := parseInt(text)
		if err != nil {
			return fmt.Errorf("setay: %w", err)
		}
		if target.OverflowInt(n) {
			return numberOutOfRange(text, target.Type())
		}
		target.SetInt(n)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		n, err := parseUint(text)
		if err != nil {
			return fmt.Errorf("setay: %w", err)
		}
		if target.OverflowUint(n) {
			return numberOutOfRange(text, target.Type())
		}
		target.SetUint(n)
	case reflect.Float32, reflect.Float64:
		f, err := parseFloat(text)
		if err != nil {
			return fmt.Errorf("setay: %w", err)
		}
		if target.OverflowFloat(f) {
			return numberOutOfRange(text, target.Type())
		}
		target.SetFloat(f)
	case reflect.Interface:
		// Pick int64 or float64 based on the literal's grammar class. An integer
		// too large for int64 becomes a uint64 when it fits there.
		if isIntegerText(text) {
			neg, mag, err := parseInteger(text)
			if err != nil {
				return fmt.Errorf("setay: %w", err)
			}
			if !neg && mag > math.MaxInt64 {
				target.Set(reflect.ValueOf(mag))
				return nil
			}
			n, err := parseInt(text)
			if err != nil {
				return fmt.Errorf("setay: %w", err)
			}
			target.Set(reflect.ValueOf(n))
		} else {
			f, err := parseFloat(text)
			if err != nil {
				return fmt.Errorf("setay: %w", err)
			}
			target.Set(reflect.ValueOf(f))
		}
	default:
		return fmt.Errorf("setay: cannot set number into %s", target.Type())
	}
	return nil
}

func (u *unmarshaler) unmarshalList(list *DefSetayList, target reflect.Value) error {
	if target.Kind() == reflect.Interface {
		// Decode into []interface{}
		result := []interface{}{} // an empty list is not null
		if len(list.Elements) > 0 {
			elements := list.Elements[0]
			values := collectValues(elements)
			result = make([]interface{}, len(values))
			for i, val := range values {
				var elem interface{}
				elemVal := reflect.ValueOf(&elem).Elem()
				if err := u.unmarshalValue(val, elemVal); err != nil {
					return err
				}
				result[i] = elem
			}
		}
		target.Set(reflect.ValueOf(result))
		return nil
	}

	if target.Kind() == reflect.Array {
		return u.unmarshalListToArray(list, target)
	}
	if target.Kind() != reflect.Slice {
		return fmt.Errorf("setay: cannot unmarshal list into %s", target.Type())
	}

	if len(list.Elements) == 0 {
		target.Set(reflect.MakeSlice(target.Type(), 0, 0))
		return nil
	}

	elements := list.Elements[0]
	values := collectValues(elements)
	slice := reflect.MakeSlice(target.Type(), len(values), len(values))
	for i, val := range values {
		u.pushPath(strconv.Itoa(i))
		err := u.unmarshalValue(val, slice.Index(i))
		u.popPath()
		if err != nil {
			return err
		}
	}
	target.Set(slice)
	return nil
}

// unmarshalListToArray fills an array from a list. A shorter list leaves the rest
// at the zero value; a longer one is an error, as its end would be lost.
func (u *unmarshaler) unmarshalListToArray(list *DefSetayList, target reflect.Value) error {
	var values []*DefSetayValue
	if len(list.Elements) > 0 {
		values = collectValues(list.Elements[0])
	}
	if len(values) > target.Len() {
		return fmt.Errorf("setay: a list of %d items does not fit in %s", len(values), target.Type())
	}
	array := reflect.New(target.Type()).Elem()
	for i, val := range values {
		u.pushPath(strconv.Itoa(i))
		err := u.unmarshalValue(val, array.Index(i))
		u.popPath()
		if err != nil {
			return err
		}
	}
	target.Set(array)
	return nil
}

func (u *unmarshaler) setUtcTs(utcts *DefSetayUtcTs, target reflect.Value) error {
	// Extract the string value inside UtcTs(...)
	s, err := u.decodeString(utcts.Value)
	if err != nil {
		return fmt.Errorf("setay: UtcTs variable resolution: %w", err)
	}
	return u.setTime(s, target)
}

// setTime parses the text of a timestamp and stores it in target.
func (u *unmarshaler) setTime(s string, target reflect.Value) error {
	// Try parsing various time formats
	formats := []string{
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05Z",
		"2006-01-02T15:04:05Z",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05.999999999Z",
		"2006-01-02T15:04:05.999999999Z",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02T15:04:05-07:00",
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02T15:04:05.999999999-07:00",
		"2006-01-02 15:04:05+07:00",
		"2006-01-02T15:04:05+07:00",
	}

	var t time.Time
	var parseErr error
	for _, format := range formats {
		t, parseErr = time.Parse(format, s)
		if parseErr == nil {
			break
		}
	}
	if parseErr != nil {
		return fmt.Errorf("setay: cannot parse UtcTs %q: %w", s, parseErr)
	}

	if target.Kind() == reflect.Interface {
		target.Set(reflect.ValueOf(t))
		return nil
	}
	if target.Type() == reflect.TypeOf(time.Time{}) {
		target.Set(reflect.ValueOf(t))
		return nil
	}
	if target.Kind() == reflect.String {
		target.SetString(s)
		return nil
	}

	// Check for wantai timestamp types (types implementing ToTime() time.Time).
	// Wantai types are named types backed by integer primitives (int64, int32, uint32).
	// We convert time.Time to the appropriate integer representation based on the type name.
	if reflect.PointerTo(target.Type()).Implements(toTimerType) || target.Type().Implements(toTimerType) {
		return u.setWantaiTs(t, target)
	}

	return fmt.Errorf("setay: cannot set UtcTs into %s", target.Type())
}

// setWantaiTs converts a time.Time to a wantai timestamp type and sets it on target.
// The conversion is based on the type name to determine the appropriate precision.
func (u *unmarshaler) setWantaiTs(t time.Time, target reflect.Value) error {
	typeName := target.Type().Name()
	tUTC := t.UTC()

	var intVal int64
	switch typeName {
	case "UtcNanoTs":
		intVal = tUTC.UnixNano()
		if !time.Unix(0, intVal).Equal(tUTC) {
			return timeOutOfRange(tUTC, target.Type())
		}
	case "UtcMicroTs":
		intVal = tUTC.UnixMicro()
	case "UtcMilliTs":
		intVal = tUTC.UnixMilli()
	case "UtcSecTsS32", "UtcSecTsU32", "UtcSecTsS32Ep2k", "UtcSecTsU32Ep2k":
		unixSec := tUTC.Unix()
		if typeName == "UtcSecTsS32Ep2k" || typeName == "UtcSecTsU32Ep2k" {
			// Epoch 2000: subtract seconds between 1970-01-01 and 2000-01-01
			const epoch2k = 946684800 // 2000-01-01T00:00:00Z in Unix seconds
			unixSec -= epoch2k
		}
		intVal = unixSec
	default:
		// Fallback: try seconds-level precision
		intVal = tUTC.Unix()
	}

	switch target.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if target.OverflowInt(intVal) {
			return timeOutOfRange(tUTC, target.Type())
		}
		target.SetInt(intVal)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		if intVal < 0 || target.OverflowUint(uint64(intVal)) {
			return timeOutOfRange(tUTC, target.Type())
		}
		target.SetUint(uint64(intVal))
	default:
		return fmt.Errorf("setay: cannot set UtcTs into wantai type %s (kind %s)", target.Type(), target.Kind())
	}
	return nil
}

// timeOutOfRange reports a timestamp that target type t cannot hold.
func timeOutOfRange(ts time.Time, t reflect.Type) error {
	return fmt.Errorf("setay: UtcTs %s does not fit in %s: %w", ts.Format(time.RFC3339Nano), t, strconv.ErrRange)
}

// decodeString extracts the unescaped string content from a SetayString node.
// An error is returned when variable resolution inside a DQ string fails, or when
// a \u / \U escape names an invalid Unicode code point.
func (u *unmarshaler) decodeString(str *DefSetayString) (string, error) {
	inner := str.AnonymousField1
	switch v := inner.(type) {
	case *DefSetayDqString:
		return u.decodeStringContent(v.Content)
	case *DefSetaySqString:
		return u.decodeSqStringContent(v.Content)
	default:
		// Fallback: strip quotes from raw text
		raw := u.textOf(str.GetAuthority())
		if len(raw) >= 2 {
			return raw[1 : len(raw)-1], nil
		}
		return raw, nil
	}
}

func (u *unmarshaler) decodeStringContent(contents []*DefSetayDqStringContent) (string, error) {
	var sb strings.Builder
	nextEsc := func(j int) (*DefSetayEscapeSequence, bool) {
		if j < 0 || j >= len(contents) {
			return nil, false
		}
		e, ok := contents[j].AnonymousField1.(*DefSetayEscapeSequence)
		return e, ok
	}
	for i := 0; i < len(contents); i++ {
		switch v := contents[i].AnonymousField1.(type) {
		case *DefSetayVarRef:
			// Variable interpolation inside a DQ string — errors propagate to the caller.
			resolved, err := u.resolveVarRef(v)
			if err != nil {
				return "", err
			}
			sb.WriteString(resolved)
		case *DefSetayEscapeSequence:
			extra, err := u.writeEscapeSeq(&sb, v, i, nextEsc)
			if err != nil {
				return "", err
			}
			i += extra
		case *DefSetayDqNormalChar:
			sb.WriteString(u.textOf(v.GetAuthority()))
		default:
			sb.WriteString(u.textOf(contents[i].GetAuthority()))
		}
	}
	return sb.String(), nil
}

func (u *unmarshaler) decodeSqStringContent(contents []*DefSetaySqStringContent) (string, error) {
	var sb strings.Builder
	nextEsc := func(j int) (*DefSetayEscapeSequence, bool) {
		if j < 0 || j >= len(contents) {
			return nil, false
		}
		e, ok := contents[j].AnonymousField1.(*DefSetayEscapeSequence)
		return e, ok
	}
	for i := 0; i < len(contents); i++ {
		switch v := contents[i].AnonymousField1.(type) {
		case *DefSetayEscapeSequence:
			extra, err := u.writeEscapeSeq(&sb, v, i, nextEsc)
			if err != nil {
				return "", err
			}
			i += extra
		case *DefSetaySqNormalChar:
			sb.WriteString(u.textOf(v.GetAuthority()))
		default:
			sb.WriteString(u.textOf(contents[i].GetAuthority()))
		}
	}
	return sb.String(), nil
}

// writeEscapeSeq decodes the escape at index i into sb. For a \u high surrogate
// it combines with an immediately following \u low surrogate into one code point
// (UTF-16 style — accepted for interoperability with data from UTF-16-era
// systems, e.g. JSON). It returns how many *following* content items it also
// consumed (0, or 1 when a pair was combined). nextEsc returns the escape node
// at index j when the content item there is an escape sequence.
func (u *unmarshaler) writeEscapeSeq(sb *strings.Builder, seq *DefSetayEscapeSequence, i int, nextEsc func(j int) (*DefSetayEscapeSequence, bool)) (extra int, err error) {
	n, form, isUni := u.unicodeEscapeValue(seq)
	if !isUni {
		sb.WriteString(u.decodeSimpleEscape(seq))
		return 0, nil
	}
	// \U names a scalar value directly; it never participates in a pair.
	if form == 'U' {
		if n < 0 || n > maxRune || isSurrogate(n) {
			return 0, u.invalidCodePoint(seq, n)
		}
		sb.WriteRune(rune(n))
		return 0, nil
	}
	// form == 'u' (0x0000-0xFFFF).
	if isHighSurrogate(n) {
		if lo, ok := nextEsc(i + 1); ok {
			if ln, lform, lok := u.unicodeEscapeValue(lo); lok && lform == 'u' && isLowSurrogate(ln) {
				sb.WriteRune(utf16.DecodeRune(rune(n), rune(ln)))
				return 1, nil
			}
		}
		return 0, u.unpairedSurrogate(seq, n)
	}
	if isLowSurrogate(n) {
		return 0, u.unpairedSurrogate(seq, n)
	}
	sb.WriteRune(rune(n))
	return 0, nil
}

// decodeSimpleEscape decodes an escape that is not \u / \U: a control escape
// (\n \r \t \0), \xHH (always 0x00-0x7F, a valid code point), or '\' + an ASCII
// symbol (which yields the symbol itself).
func (u *unmarshaler) decodeSimpleEscape(esc *DefSetayEscapeSequence) string {
	t := u.textOf(esc.GetAuthority())
	if len(t) < 2 {
		return t
	}
	switch t[1] {
	case 't':
		return "\t"
	case 'r':
		return "\r"
	case 'n':
		return "\n"
	case '0':
		return "\x00"
	case 'x':
		// ParseInt cannot fail: the grammar requires exactly 2 hex digits, 0x00-0x7F.
		if len(t) == 4 {
			n, _ := strconv.ParseInt(t[2:4], 16, 32)
			return string(rune(n))
		}
	}
	// '\' + a single ASCII symbol (covers \\ \" \' and every other symbol).
	return t[1:]
}

// unicodeEscapeValue reports whether esc is a \uXXXX or \UXXXXXXXX escape and, if
// so, its raw numeric code-point value and the form ('u' or 'U').
func (u *unmarshaler) unicodeEscapeValue(esc *DefSetayEscapeSequence) (n int64, form byte, ok bool) {
	t := u.textOf(esc.GetAuthority())
	switch {
	case len(t) == 6 && t[1] == 'u':
		n, _ = strconv.ParseInt(t[2:6], 16, 32)
		return n, 'u', true
	case len(t) == 10 && t[1] == 'U':
		n, _ = strconv.ParseInt(t[2:10], 16, 64)
		return n, 'U', true
	}
	return 0, 0, false
}

const maxRune = 0x10FFFF

func isHighSurrogate(n int64) bool { return n >= 0xD800 && n <= 0xDBFF }
func isLowSurrogate(n int64) bool  { return n >= 0xDC00 && n <= 0xDFFF }
func isSurrogate(n int64) bool     { return n >= 0xD800 && n <= 0xDFFF }

func (u *unmarshaler) invalidCodePoint(esc *DefSetayEscapeSequence, n int64) error {
	return fmt.Errorf("setay: invalid Unicode code point in escape \"%s\": U+%04X is not a valid scalar value (a surrogate, or beyond U+10FFFF)", u.textOf(esc.GetAuthority()), n)
}

func (u *unmarshaler) unpairedSurrogate(esc *DefSetayEscapeSequence, n int64) error {
	return fmt.Errorf("setay: unpaired UTF-16 surrogate in escape \"%s\": U+%04X — a \\uD800-\\uDBFF high surrogate must be immediately followed by a \\uDC00-\\uDFFF low surrogate (or use \\U for the code point)", u.textOf(esc.GetAuthority()), n)
}

// unmarshalSet populates a map[K]struct{} from a SetaySet node.
func (u *unmarshaler) unmarshalSet(set *DefSetaySet, target reflect.Value) error {
	for target.Kind() == reflect.Ptr {
		if target.IsNil() {
			target.Set(reflect.New(target.Type().Elem()))
		}
		target = target.Elem()
	}

	if target.Kind() == reflect.Interface && target.NumMethod() == 0 {
		m := reflect.ValueOf(make(map[interface{}]struct{}))
		if err := u.unmarshalSet(set, m); err != nil {
			return err
		}
		target.Set(m)
		return nil
	}
	if target.Kind() != reflect.Map {
		return fmt.Errorf("setay: cannot unmarshal set into %s", target.Type())
	}
	emptyStruct := reflect.TypeOf(struct{}{})
	if target.Type().Elem() != emptyStruct {
		return fmt.Errorf("setay: cannot unmarshal set into %s (value type must be struct{})", target.Type())
	}

	if target.IsNil() {
		target.Set(reflect.MakeMap(target.Type()))
	}

	switch v := set.Body.AnonymousField1.(type) {
	case *DefSetaySetEmpty:
		// empty set — map already initialized, nothing to do
		return nil
	case *DefSetaySetEntries:
		keyType := target.Type().Key()
		structVal := reflect.ValueOf(struct{}{})
		for _, entry := range collectSetEntries(v) {
			keyVal := reflect.New(keyType).Elem()
			if err := u.unmarshalSetKey(entry.Key, keyVal); err != nil {
				return err
			}
			target.SetMapIndex(keyVal, structVal)
		}
		return nil
	default:
		return fmt.Errorf("setay: unexpected set body type")
	}
}

// unmarshalSetKey converts a SetaySetKey node into a Go reflect.Value.
func (u *unmarshaler) unmarshalSetKey(key *DefSetaySetKey, target reflect.Value) error {
	for target.Kind() == reflect.Ptr {
		if target.IsNil() {
			target.Set(reflect.New(target.Type().Elem()))
		}
		target = target.Elem()
	}

	switch v := key.AnonymousField1.(type) {
	case *DefSetayVarRef:
		resolved, err := u.resolveVarRef(v)
		if err != nil {
			return err
		}
		return u.setFromString(target, resolved)
	case *DefSetayNull:
		return u.setNull(target)
	case *DefSetayTrue:
		return u.setBool(target, true)
	case *DefSetayFalse:
		return u.setBool(target, false)
	case *DefSetayString:
		s, err := u.decodeString(v)
		if err != nil {
			return err
		}
		return u.setString(target, s)
	case *DefSetayNumber:
		numText := u.textOf(v.GetAuthority())
		return u.setNumber(target, numText)
	case *DefSetayUtcTs:
		return u.setUtcTs(v, target)
	default:
		return fmt.Errorf("setay: unsupported set key type")
	}
}

// collectSetEntries gathers all entries from SetaySetEntries.
func collectSetEntries(entries *DefSetaySetEntries) []*DefSetaySetEntry {
	result := []*DefSetaySetEntry{entries.First}
	for _, e := range entries.Rest {
		result = append(result, e)
	}
	return result
}

// collectValues extracts all values from ListElements.
func collectValues(elements *DefSetayListElements) []*DefSetayValue {
	result := []*DefSetayValue{elements.First}
	for _, sep := range elements.Rest {
		result = append(result, sep.Value)
	}
	return result
}

// resolveVarRef resolves a ${VAR ?: fallback} reference.
// It walks the fallback chain recursively until a value is found or all
// options are exhausted, in which case it returns an error.
func (u *unmarshaler) resolveVarRef(ref *DefSetayVarRef) (string, error) {
	varName := u.textOf(ref.Expr.VarName.GetAuthority())

	val, ok, err := resolveVar(varName)
	if err != nil {
		return "", fmt.Errorf("setay: variable resolver error for %q: %w", varName, err)
	}
	if ok {
		return val, nil
	}

	// Not found — try fallback chain.
	if len(ref.Expr.Fallback) > 0 {
		return u.resolveFallback(ref.Expr.Fallback[0])
	}

	return "", fmt.Errorf("setay: variable %q is not defined and has no fallback", varName)
}

// resolveFallback evaluates a single fallback node (and recurses into .Next).
func (u *unmarshaler) resolveFallback(fb *DefSetayVarFallback) (string, error) {
	v := fb.Value.AnonymousField1
	switch node := v.(type) {
	case *DefSetayVarRef:
		// Another variable reference as fallback — try it.
		varName := u.textOf(node.Expr.VarName.GetAuthority())
		val, ok, err := resolveVar(varName)
		if err != nil {
			return "", fmt.Errorf("setay: variable resolver error for %q: %w", varName, err)
		}
		if ok {
			return val, nil
		}
		// Not found — continue the chain inside this VarRef's own fallback.
		if len(node.Expr.Fallback) > 0 {
			result, err2 := u.resolveFallback(node.Expr.Fallback[0])
			if err2 == nil {
				return result, nil
			}
			// All errors from the recursive call propagate upward.
			// (undefined variable / fallback exhausted / resolver error — none are excluded)
			return "", err2
		}
		// Still not found — try the sibling Next chain.
		if len(fb.Next) > 0 {
			return u.resolveFallback(fb.Next[0])
		}
		return "", fmt.Errorf("setay: variable %q is not defined and has no more fallbacks", varName)
	case *DefSetayVarName:
		// Bare variable name as fallback: ${A ?: B ?: "last"} — B is resolved as a variable.
		varName := u.textOf(node.GetAuthority())
		val, ok, err := resolveVar(varName)
		if err != nil {
			return "", fmt.Errorf("setay: variable resolver error for %q: %w", varName, err)
		}
		if ok {
			return val, nil
		}
		// Variable B not found — continue to next fallback.
		if len(fb.Next) > 0 {
			return u.resolveFallback(fb.Next[0])
		}
		return "", fmt.Errorf("setay: variable %q is not defined and has no more fallbacks", varName)
	case *DefSetayString:
		// Literal string fallback.
		s, err := u.decodeString(node)
		if err != nil {
			return "", err
		}
		return s, nil
	case *DefSetayNumber:
		// Literal number fallback — return as-is string.
		return u.textOf(node.GetAuthority()), nil
	case *DefSetayTrue:
		// Literal boolean true fallback — return "true" so setFromString can coerce to bool.
		return "true", nil
	case *DefSetayFalse:
		// Literal boolean false fallback — return "false" so setFromString can coerce to bool.
		return "false", nil
	default:
		return u.textOf(fb.Value.GetAuthority()), nil
	}
}

// setFromString coerces a resolved variable string value to the target reflect.Value.
// Strings go to string/interface; numbers are parsed when the target is numeric.
func (u *unmarshaler) setFromString(target reflect.Value, s string) error {
	switch target.Kind() {
	case reflect.String:
		target.SetString(s)
		return nil
	case reflect.Interface:
		target.Set(reflect.ValueOf(s))
		return nil
	case reflect.Bool:
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "true", "1", "yes":
			target.SetBool(true)
		case "false", "0", "no", "":
			target.SetBool(false)
		default:
			return fmt.Errorf("setay: cannot parse %q as bool", s)
		}
		return nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64:
		return u.setNumber(target, s)
	default:
		return fmt.Errorf("setay: cannot set variable (string %q) into %s", s, target.Type())
	}
}

// isIntegerText reports whether a numeric literal is an integer (as opposed to
// a float). It mirrors the grammar's classification: a prefixed literal
// (0x/0X, 0b/0B, 0o/0O, 0d/0D) is always an integer, even when its hex digits
// include 'e'/'E' (e.g. 0xE, 0xBEEF). Only a prefix-less token containing '.',
// 'e', or 'E' is a float. This is used when decoding into an interface{} target,
// where setay must choose a concrete Go type (int64 vs float64) on its own.
func isIntegerText(s string) bool {
	s = strings.TrimPrefix(s, "-")
	switch {
	case strings.HasPrefix(s, "0x"), strings.HasPrefix(s, "0X"),
		strings.HasPrefix(s, "0b"), strings.HasPrefix(s, "0B"),
		strings.HasPrefix(s, "0o"), strings.HasPrefix(s, "0O"),
		strings.HasPrefix(s, "0d"), strings.HasPrefix(s, "0D"):
		return true
	}
	return !strings.ContainsAny(s, ".eE")
}

// splitInteger takes an integer literal apart into its sign, digits, and base.
func splitInteger(s string) (neg bool, digits string, base int) {
	digits, base = s, 10
	switch {
	case strings.HasPrefix(digits, "-"):
		neg = true
		digits = digits[1:]
	case strings.HasPrefix(digits, "+"):
		// Not in the grammar, but a variable's value may carry it.
		digits = digits[1:]
	}
	if len(digits) >= 2 && digits[0] == '0' {
		switch digits[1] {
		case 'x', 'X':
			base, digits = 16, digits[2:]
		case 'b', 'B':
			base, digits = 2, digits[2:]
		case 'o', 'O':
			base, digits = 8, digits[2:]
		case 'd', 'D':
			digits = digits[2:]
		}
	}
	return neg, digits, base
}

// parseInteger parses an integer string, handling prefixes, into a sign and a
// magnitude. Keeping the two apart lets it hold the whole range of both int64
// (whose minimum has no positive counterpart) and uint64.
func parseInteger(s string) (neg bool, mag uint64, err error) {
	neg, digits, base := splitInteger(s)
	mag, err = strconv.ParseUint(digits, base, 64)
	if err != nil {
		return false, 0, err
	}
	return neg, mag, nil
}

// parseInt parses an integer string that must fit in an int64.
func parseInt(s string) (int64, error) {
	neg, mag, err := parseInteger(s)
	if err != nil {
		return 0, err
	}
	if neg {
		if mag > 1<<63 {
			return 0, &strconv.NumError{Func: "ParseInt", Num: s, Err: strconv.ErrRange}
		}
		return -int64(mag), nil
	}
	if mag > math.MaxInt64 {
		return 0, &strconv.NumError{Func: "ParseInt", Num: s, Err: strconv.ErrRange}
	}
	return int64(mag), nil
}

// parseUint parses an integer string that must fit in a uint64. Only a zero may
// carry a minus sign.
func parseUint(s string) (uint64, error) {
	neg, mag, err := parseInteger(s)
	if err != nil {
		return 0, err
	}
	if neg && mag != 0 {
		return 0, &strconv.NumError{Func: "ParseUint", Num: s, Err: strconv.ErrRange}
	}
	return mag, nil
}

// numberOutOfRange reports a number that target type t cannot hold.
func numberOutOfRange(text string, t reflect.Type) error {
	return fmt.Errorf("setay: number %s does not fit in %s: %w", text, t, strconv.ErrRange)
}

// parseFloat parses a float string. A prefixed integer (0x, 0b, 0o, 0d) counts as
// the number it denotes, just as a plain integer does.
func parseFloat(s string) (float64, error) {
	neg, digits, base := splitInteger(s)
	unsigned := strings.TrimLeft(s, "+-")
	prefixed := len(digits) != len(unsigned)
	if prefixed && !strings.HasPrefix(digits, "-") && !strings.HasPrefix(digits, "+") {
		if n, ok := new(big.Int).SetString(digits, base); ok {
			f, _ := new(big.Float).SetInt(n).Float64()
			if math.IsInf(f, 0) {
				return 0, &strconv.NumError{Func: "ParseFloat", Num: s, Err: strconv.ErrRange}
			}
			if neg {
				f = -f
			}
			return f, nil
		}
	}
	return strconv.ParseFloat(s, 64)
}
