// Package inputlimits finds out whether text that failed to parse goes beyond
// what the generated parser accepts. The parser treats a limit like any other
// mismatch, tries the next alternative, and so ends up reporting an unrelated
// syntax error. It is separate from the library because cmd/setay has a parser of
// its own.
package inputlimits

import "fmt"

// SafeNesting is how deep dicts, lists and sets nest without ever reaching the
// parser's depth limit of 2000 grammar rules, of which a level takes at most 7.
const SafeNesting = 250

// Nesting returns how deep the brackets in input nest, outside strings and
// comments.
func Nesting(input string) int {
	rs := []rune(input)
	depth, most := 0, 0
	for i := skipSpacing(rs, 0); i < len(rs); i = skipSpacing(rs, i) {
		switch c := rs[i]; c {
		case '\'', '"':
			for i++; i < len(rs) && rs[i] != c; {
				i += stringItemLength(rs[i:], c == '"')
			}
		case '{', '[':
			depth++
			most = max(most, depth)
		case '}', ']':
			depth--
		}
		i++
	}
	return most
}

// TooLong scans input for a string, comment, run of spacing, or container longer
// than the parser accepts, and describes the first one, or returns "". maxRepeat
// is the parser's MaxRepeatCount: its loops spend one round noticing the end, and
// a container's first item is outside the loop while a string's is not.
func TooLong(input string, maxRepeat int) string {
	maxString := maxRepeat - 1
	rs := []rune(input)
	n := len(rs)
	if n < maxRepeat {
		return "" // too short to hold that many items of anything
	}
	exceeded := func(what string, pos, limit int) string {
		line, col := lineCol(rs, pos)
		return fmt.Sprintf("the %s at line %d, column %d is too long (the parser reads at most %d items)", what, line, col, limit)
	}

	type container struct {
		pos  int
		seps int
	}
	var stack []container
	spacing, spacingStart := 0, 0

	for i := 0; i < n; {
		start := i
		c := rs[i]
		switch c {
		case ' ', '\t', '\n', '\r', '\ufeff', '#':
			if spacing == 0 {
				spacingStart = i
			}
			spacing++
			if c == '#' {
				items := 0
				if i+1 < n && rs[i+1] == '{' {
					i += 2
					for i < n && !(rs[i] == '}' && i+1 < n && rs[i+1] == '#') {
						i++
						items++
					}
					i += 2
				} else {
					// The character after '#' belongs to the marker, not the body.
					i++
					if i < n && rs[i] != '\n' && rs[i] != '\r' {
						i++
					}
					for i < n && rs[i] != '\n' && rs[i] != '\r' {
						i++
						items++
					}
				}
				if items > maxString {
					return exceeded("comment", start, maxString)
				}
			} else if c == '\r' && i+1 < n && rs[i+1] == '\n' {
				i += 2
			} else {
				i++
			}
			if spacing > maxString {
				return exceeded("run of spacing", spacingStart, maxString)
			}
			continue
		}
		spacing = 0

		switch c {
		case '\'', '"':
			items := 0
			i++
			for i < n && rs[i] != c {
				i += stringItemLength(rs[i:], c == '"')
				items++
			}
			i++
			if items > maxString {
				return exceeded("string", start, maxString)
			}
			continue
		case '{', '[':
			stack = append(stack, container{pos: i})
		case '}', ']':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case ';', ',':
			if len(stack) > 0 {
				top := &stack[len(stack)-1]
				// A trailing separator is not followed by another item.
				j := skipSpacing(rs, i+1)
				if j < n && rs[j] != '}' && rs[j] != ']' {
					top.seps++
				}
				if top.seps >= maxRepeat {
					return exceeded("list, dict or set", top.pos, maxRepeat)
				}
			}
		}
		i++
	}
	return ""
}

// skipSpacing returns the index of the first rune at or after i that is neither
// whitespace nor part of a comment.
func skipSpacing(rs []rune, i int) int {
	n := len(rs)
	for i < n {
		switch rs[i] {
		case ' ', '\t', '\n', '\r', '\ufeff':
			i++
		case '#':
			if i+1 < n && rs[i+1] == '{' {
				i += 2
				for i+1 < n && !(rs[i] == '}' && rs[i+1] == '#') {
					i++
				}
				i += 2
			} else {
				for i < n && rs[i] != '\n' && rs[i] != '\r' {
					i++
				}
			}
		default:
			return i
		}
	}
	return n
}

// stringItemLength returns how many runes the string content item at the start
// of rs takes: an escape sequence or a ${...} reference counts as one item.
func stringItemLength(rs []rune, interpolates bool) int {
	switch {
	case rs[0] == '\\' && len(rs) > 1:
		switch rs[1] {
		case 'x':
			return min(4, len(rs))
		case 'u':
			return min(6, len(rs))
		case 'U':
			return min(10, len(rs))
		}
		return 2
	case interpolates && rs[0] == '$' && len(rs) > 1 && rs[1] == '{':
		depth := 0
		for i := 1; i < len(rs); i++ {
			switch rs[i] {
			case '\\':
				i++
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					return i + 1
				}
			case '\'', '"':
				// A string inside the reference, which may hold braces.
				q := rs[i]
				for i++; i < len(rs) && rs[i] != q; i++ {
					if rs[i] == '\\' {
						i++
					}
				}
			}
		}
		return len(rs)
	}
	return 1
}

// lineCol returns the 1-based line and column of rune offset pos.
func lineCol(rs []rune, pos int) (line, col int) {
	line, col = 1, 1
	for i := 0; i < pos && i < len(rs); i++ {
		if rs[i] == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	return line, col
}
