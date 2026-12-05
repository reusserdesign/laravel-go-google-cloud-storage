package gcs

import (
	"fmt"
	"io/fs"
	"net/url"
	"strings"
	"unicode"
)

// clean returns path without empty and . segments, or an error that matches
// [fs.ErrInvalid] when it starts with a slash, climbs with .., or has a
// backslash or a control character, as the paths of the storage package's
// disks. Only a directory may be empty, for the disk's root.
func clean(op, path string, directory bool) (string, error) {
	invalid := func(reason string) (string, error) {
		return "", &fs.PathError{Op: op, Path: path, Err: fmt.Errorf("%w: %s", fs.ErrInvalid, reason)}
	}
	if strings.HasPrefix(path, "/") || strings.ContainsFunc(path, func(r rune) bool { return r == '\\' || unicode.IsControl(r) }) {
		return invalid("storage paths are relative, with no backslashes or control characters")
	}

	var segments []string
	for segment := range strings.SplitSeq(path, "/") {
		switch segment {
		case "", ".":
		case "..":
			return invalid("storage paths can't climb with ..")
		default:
			segments = append(segments, segment)
		}
	}
	if len(segments) == 0 && !directory {
		return invalid("the path names no file")
	}

	return strings.Join(segments, "/"), nil
}

// escapePath escapes each of path's segments for a URL.
func escapePath(path string) string {
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}

	return strings.Join(segments, "/")
}
