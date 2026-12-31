package hostsblock

import (
	"bytes"
	"slices"
	"strings"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
)

// Newline is a line ending of a hosts file.
type Newline string

// The two line endings.
const (
	LF   Newline = "\n"
	CRLF Newline = "\r\n"
)

// asciiSpace is the white space of a hosts file. The functions of the bytes package also
// remove Unicode spaces, which are text for the resolver and for 1.1.x.
const asciiSpace = " \t\n\v\f\r"

// Complete reports whether all four redirects are active inside a valid block.
func Complete(content []byte) bool {
	lines := splitLines(content)
	found, err := findBlock(lines)
	return err == nil && found != nil && found.isComplete(lines)
}

// ActiveHosts returns the redirected game hosts of the whole file in alphabetical order.
// It also finds redirects outside the block and in a damaged one.
func ActiveHosts(content []byte) []string {
	return activeHosts(splitLines(content))
}

// Add returns the content with a complete block. It appends the block, or renews an
// incomplete one in its place. A content that needs no change is returned as it is. The
// fallback is the line ending for a content that has none.
//
// If the content has no final newline, the block gets none either. Remove uses this to
// give back the exact original. Text after the END marker gets its own line.
//
// Damaged markers give a *MarkerError.
func Add(content []byte, fallback Newline) ([]byte, error) {
	lines := splitLines(content)
	found, err := findBlock(lines)
	if err != nil {
		return nil, err
	}
	if found != nil {
		return renew(content, lines, *found, fallback), nil
	}
	newline := newlineOf(lines, fallback)
	if len(content) > 0 && !bytes.HasSuffix(content, []byte("\n")) {
		return slices.Concat(content, []byte(newline), blockText(newline)), nil
	}
	return slices.Concat(content, blockText(newline), []byte(newline)), nil
}

// renew replaces the block, unless it is complete and has no text after its END marker.
func renew(content []byte, lines [][]byte, old block, fallback Newline) []byte {
	last := lines[old.end]
	ending := last[len(bytes.TrimRight(last, "\r\n")):]
	newline := newlineOf(lines[:old.start+1], fallback)
	if text := textAfterEndMarker(last); text != nil {
		ending = append([]byte(newline), text...)
	} else if old.isComplete(lines) {
		return content
	}
	return slices.Concat(join(lines[:old.start]), blockText(newline), ending, join(lines[old.end+1:]))
}

// Remove returns the content without the block. Text after the END marker stays as its
// own line. A content without a block is returned as it is.
//
// Damaged markers give a *MarkerError.
func Remove(content []byte) ([]byte, error) {
	lines := splitLines(content)
	found, err := findBlock(lines)
	if err != nil {
		return nil, err
	}
	if found == nil {
		return content, nil
	}
	first, last := lines[found.start], lines[found.end]
	before := join(lines[:found.start])
	text := textAfterEndMarker(last)
	if text == nil && !bytes.HasSuffix(last, []byte("\n")) {
		// The original had no final newline: Add put one before the block.
		before = bytes.TrimSuffix(before, []byte(newlineOf([][]byte{first}, LF)))
	}
	return slices.Concat(before, text, join(lines[found.end+1:])), nil
}

// blockText is the block without a final newline.
func blockText(newline Newline) []byte {
	hosts := core.GameHosts()
	lines := make([]string, 0, len(hosts)+2)
	lines = append(lines, core.HostsMarkerStart)
	for _, host := range hosts {
		lines = append(lines, core.RedirectAddress+" "+host)
	}
	lines = append(lines, core.HostsMarkerEnd)
	return []byte(strings.Join(lines, string(newline)))
}

// splitLines splits after each LF and keeps the line endings. A lone CR does not end a
// line for the resolver.
func splitLines(content []byte) [][]byte {
	return slices.Collect(bytes.Lines(content))
}

func join(lines [][]byte) []byte {
	return bytes.Join(lines, nil)
}

// newlineOf returns the ending of the last line that has one.
func newlineOf(lines [][]byte, fallback Newline) Newline {
	for _, line := range slices.Backward(lines) {
		if bytes.HasSuffix(line, []byte(CRLF)) {
			return CRLF
		}
		if bytes.HasSuffix(line, []byte(LF)) {
			return LF
		}
	}
	return fallback
}

// activeHosts returns the game hosts that these lines send to the proxy.
func activeHosts(lines [][]byte) []string {
	var active []string
	for _, line := range lines {
		text, _, _ := bytes.Cut(line, []byte("#"))
		fields := bytes.FieldsFunc(text, isSpace)
		if len(fields) == 0 || string(fields[0]) != core.RedirectAddress {
			continue
		}
		for _, host := range core.GameHosts() {
			if slices.ContainsFunc(fields[1:], func(name []byte) bool { return equalName(name, host) }) {
				active = append(active, host)
			}
		}
	}
	slices.Sort(active)
	return slices.Compact(active)
}

func isSpace(r rune) bool {
	return strings.ContainsRune(asciiSpace, r)
}

// equalName compares a name with a lower-case host. Only ASCII letters have two cases in
// a host name, and bytes.EqualFold knows more.
func equalName(name []byte, host string) bool {
	if len(name) != len(host) {
		return false
	}
	for i, c := range name {
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != host[i] {
			return false
		}
	}
	return true
}
