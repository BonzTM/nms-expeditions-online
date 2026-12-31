package hostsblock

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
)

// MarkerError says that the markers do not enclose exactly one block. Nobody can tell
// then which lines belong to the program, so nothing may be changed.
type MarkerError struct {
	// Problem names the marker and its lines, such as "the END marker is missing (START
	// is on line 4)".
	Problem string
}

func (e *MarkerError) Error() string {
	return "the hosts block is damaged: " + e.Problem
}

func markerErrorf(format string, args ...any) error {
	return &MarkerError{Problem: fmt.Sprintf(format, args...)}
}

// block has the indexes of the START and the END line.
type block struct{ start, end int }

func (b block) isComplete(lines [][]byte) bool {
	return len(activeHosts(lines[b.start:b.end])) == len(core.GameHosts())
}

// findBlock returns nil without an error if there is no marker.
func findBlock(lines [][]byte) (*block, error) {
	start, err := findMarker(lines, core.HostsMarkerStart, "START")
	if err != nil {
		return nil, err
	}
	end, err := findMarker(lines, core.HostsMarkerEnd, "END")
	if err != nil {
		return nil, err
	}
	switch {
	case start < 0 && end < 0:
		return nil, nil
	case start < 0:
		return nil, markerErrorf("the START marker is missing (END is on line %d)", end+1)
	case end < 0:
		return nil, markerErrorf("the END marker is missing (START is on line %d)", start+1)
	case end < start:
		return nil, markerErrorf("the END marker is before the START marker (lines %d and %d)", end+1, start+1)
	}
	return &block{start, end}, nil
}

// findMarker returns the index of the only line with this marker, or -1. A line that has
// only the name of the marker counts as edited.
func findMarker(lines [][]byte, marker, name string) (int, error) {
	label := []byte(strings.TrimLeft(marker, "# "))
	found := -1
	var numbers []string
	for i, line := range lines {
		if !bytes.Contains(line, label) {
			continue
		}
		if string(bytes.Trim(line, asciiSpace)) != marker && !hasTextAfterEnd(line, marker) {
			return 0, markerErrorf("the %s marker was edited (line %d)", name, i+1)
		}
		found = i
		numbers = append(numbers, strconv.Itoa(i+1))
	}
	if len(numbers) > 1 {
		return 0, markerErrorf("the %s marker is repeated (lines %s)", name, strings.Join(numbers, ", "))
	}
	return found, nil
}

func hasTextAfterEnd(line []byte, marker string) bool {
	return marker == core.HostsMarkerEnd && textAfterEndMarker(line) != nil
}

// textAfterEndMarker returns the text of the user on the END line, or nil. Without a
// final newline, a line that somebody appends to the file lands there.
func textAfterEndMarker(line []byte) []byte {
	text, found := bytes.CutPrefix(line, []byte(core.HostsMarkerEnd))
	if !found || len(bytes.Trim(text, asciiSpace)) == 0 || bytes.Contains(text, []byte(core.HostsMarkerEnd)) {
		return nil
	}
	return text
}
