package setay

import (
	"fmt"
	"strconv"
	"strings"
)

// DuplicateKeysError reports dict keys that are given more than once in the same
// dict. Only one of the values could be kept, so Unmarshal and ParseDocument
// refuse the input instead of dropping the others. Use errors.As to get at it.
type DuplicateKeysError struct {
	// Keys has one element for each repetition, so a key given three times
	// appears twice, both with the same FirstLine.
	Keys []DuplicateKey
}

// DuplicateKey is one repetition of a dict key. Paths are dotted paths from the
// document root (e.g. "server.tls.cert"), and lines are 1-based.
type DuplicateKey struct {
	Path string
	Line int

	// FirstPath and FirstLine tell where the key was first given. FirstPath
	// differs from Path only when two spellings mean the same struct field or
	// map key, such as "Port" and "port", or '1' and '1.0' for a float key.
	FirstPath string
	FirstLine int
}

func (k DuplicateKey) String() string {
	if k.Path != k.FirstPath {
		return fmt.Sprintf("%q on line %d is the same as %q on line %d", k.Path, k.Line, k.FirstPath, k.FirstLine)
	}
	return fmt.Sprintf("%q on line %d was already given on line %d", k.Path, k.Line, k.FirstLine)
}

func (e *DuplicateKeysError) Error() string {
	texts := make([]string, len(e.Keys))
	for i, k := range e.Keys {
		texts[i] = k.String()
	}
	if len(e.Keys) == 1 {
		return "duplicate key: " + texts[0]
	}
	return fmt.Sprintf("%d duplicate keys: %s", len(e.Keys), strings.Join(texts, "; "))
}

// checkDuplicateKeys looks through a whole document for keys written twice in
// the same dict. It resolves no variables, so the answer depends on the text alone.
func checkDuplicateKeys(source []rune, root *DefSetayDict) error {
	u := &unmarshaler{source: source}
	u.findDuplicatesInDict(root)
	return u.duplicatesError()
}

func (u *unmarshaler) findDuplicatesInDict(dict *DefSetayDict) {
	entries := dictEntries(dict)
	seen := make(map[writtenKey]*DefSetayDictEntry, len(entries))
	for _, e := range entries {
		key := u.writtenKeyOf(e.Key)
		if first, ok := seen[key]; ok {
			u.recordDuplicate(e, key.text, first, key.text)
		} else {
			seen[key] = e
		}
		if val := entryValue(e); val != nil {
			u.pushPath(key.text)
			u.findDuplicatesInValue(val)
			u.popPath()
		}
	}
}

func (u *unmarshaler) findDuplicatesInValue(val *DefSetayValue) {
	if dict, ok := dictOf(val); ok {
		u.findDuplicatesInDict(dict)
	} else if list, ok := listOf(val); ok {
		for i, elem := range listValues(list) {
			u.pushPath(strconv.Itoa(i))
			u.findDuplicatesInValue(elem)
			u.popPath()
		}
	}
}

// writtenKey identifies a key by what is written. A key whose text is only known
// once its variables are resolved is identified by its source text instead.
type writtenKey struct {
	text     string
	isSource bool
}

func (u *unmarshaler) writtenKeyOf(key *DefSetayDictKey) writtenKey {
	source := writtenKey{text: u.textOf(key.GetAuthority()), isSource: true}
	str, ok := key.AnonymousField1.(*DefSetayString)
	if !ok {
		return writtenKey{text: source.text}
	}
	if dq, ok := str.AnonymousField1.(*DefSetayDqString); ok {
		for _, c := range dq.Content {
			if _, ok := c.AnonymousField1.(*DefSetayVarRef); ok {
				return source
			}
		}
	}
	text, err := u.decodeString(str)
	if err != nil {
		return source
	}
	return writtenKey{text: text}
}

// recordDuplicate notes that entry, in the container currently being visited,
// repeats the key of first.
func (u *unmarshaler) recordDuplicate(entry *DefSetayDictEntry, key string, first *DefSetayDictEntry, firstKey string) {
	u.duplicates = append(u.duplicates, DuplicateKey{
		Path: u.pathOf(key), Line: int(entry.Key.Authority.StartedLineNum),
		FirstPath: u.pathOf(firstKey), FirstLine: int(first.Key.Authority.StartedLineNum),
	})
}

func (u *unmarshaler) duplicatesError() error {
	if len(u.duplicates) == 0 {
		return nil
	}
	return &DuplicateKeysError{Keys: u.duplicates}
}
