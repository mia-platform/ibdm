// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package urlpath

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// ErrInvalidSegment is returned when a path segment is empty, "." or "..".
var ErrInvalidSegment = errors.New("invalid url path segment")

// Join returns a copy of base with every segment appended to its path, in order. Each segment is
// escaped with url.PathEscape, so a "/" inside a segment stays part of that segment and an
// already escaped sequence such as "%2e%2e" is sent literally instead of being decoded.
//
// A segment that is empty, "." or ".." is rejected with ErrInvalidSegment: escaping leaves these
// values unchanged, and joining them would drop the segment or remove the previous one from the
// path. base itself is never modified.
func Join(base *url.URL, segments ...string) (*url.URL, error) {
	joined := *base
	for _, segment := range segments {
		if err := validate(segment); err != nil {
			return nil, err
		}
		joined = *joined.JoinPath(url.PathEscape(segment))
	}
	return &joined, nil
}

// Split splits a "/" separated path into the segments Join expects, ignoring the empty segments
// produced by a leading, trailing or repeated "/". It returns ErrInvalidSegment when a segment is
// "." or "..".
func Split(path string) ([]string, error) {
	var segments []string
	for segment := range strings.SplitSeq(path, "/") {
		if segment == "" {
			continue
		}
		if err := validate(segment); err != nil {
			return nil, err
		}
		segments = append(segments, segment)
	}
	return segments, nil
}

// validate rejects the segments that cannot be appended safely.
func validate(segment string) error {
	switch segment {
	case "", ".", "..":
		return fmt.Errorf("%w: %q", ErrInvalidSegment, segment)
	default:
		return nil
	}
}
