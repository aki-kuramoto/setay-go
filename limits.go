package setay

import (
	"errors"
	"fmt"

	"github.com/aki-kuramoto/setay-go/internal/inputlimits"
)

// What the generated parser reads back. Its repetition loops spend one of their
// MaxRepeatCount rounds noticing the end. A container's first item is outside
// the loop; a string's is not.
const (
	maxStringItems    = MaxRepeatCount - 1
	maxContainerItems = MaxRepeatCount
)

// impossibleNesting is deeper than anything the parser reads, since a dict, list
// or set takes at least 3 of the grammar rules its depth limit counts.
const impossibleNesting = MaxParseDepth / 3

// repeatLimitError returns an error wrapping ErrRepeatLimitExceeded if some part
// of input is longer than the parser accepts. Like unterminatedString it only
// phrases an error for input that already failed to parse.
func repeatLimitError(input string) error {
	if what := inputlimits.TooLong(input, MaxRepeatCount); what != "" {
		return fmt.Errorf("%s: %w", what, ErrRepeatLimitExceeded)
	}
	return nil
}

// depthLimitError returns an error wrapping ErrDepthLimitExceeded if parsing
// input runs into the depth limit, which the parser hides like any other mismatch.
func depthLimitError(input string) error {
	if inputlimits.Nesting(input) <= inputlimits.SafeNesting {
		return nil
	}
	p := NewPackratParser(input)
	_, _, err := p.parseSetayDocument(0)
	hit := errors.Is(err, ErrDepthLimitExceeded)
	for _, entries := range p.memo {
		for _, e := range entries {
			hit = hit || errors.Is(e.err, ErrDepthLimitExceeded)
		}
	}
	if !hit {
		return nil
	}
	return fmt.Errorf("the input is nested too deep: %w", ErrDepthLimitExceeded)
}
