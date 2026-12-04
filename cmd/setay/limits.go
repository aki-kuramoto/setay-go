package main

import (
	"errors"
	"fmt"

	"github.com/aki-kuramoto/setay-go/internal/inputlimits"
)

// limitError returns a clearer error for source that failed to parse because it
// goes beyond a limit of the parser, and parseErr for any other.
func limitError(source string, parseErr error) error {
	if what := inputlimits.TooLong(source, MaxRepeatCount); what != "" {
		return fmt.Errorf("%s: %w", what, ErrRepeatLimitExceeded)
	}
	if inputlimits.Nesting(source) <= inputlimits.SafeNesting {
		return parseErr
	}
	p := NewPackratParser(source)
	_, _, err := p.parseSetayDocument(0)
	hit := errors.Is(err, ErrDepthLimitExceeded)
	for _, entries := range p.memo {
		for _, e := range entries {
			hit = hit || errors.Is(e.err, ErrDepthLimitExceeded)
		}
	}
	if hit {
		return fmt.Errorf("the input is nested too deep: %w", ErrDepthLimitExceeded)
	}
	return parseErr
}
