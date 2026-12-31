package dns

import (
	"errors"
	"fmt"
	"strings"
)

// The limits of RFC 1035, section 2.3.4. A name includes its length bytes and the root.
const (
	maxLabel = 63
	maxName  = 255

	// The two highest bits of a length byte mark a compression pointer.
	pointerMark = 0xC0
)

var errShortMessage = errors.New("the message is too short")

// encodeName returns the wire form of a host name in lower case: each label behind its
// length, then the empty root label. Names in this form compare with ==.
func encodeName(host string) (string, error) {
	var name strings.Builder
	for label := range strings.SplitSeq(host, ".") {
		size := len(label)
		if size == 0 || size > maxLabel {
			return "", fmt.Errorf("the host name %q has an empty or a too long label", host)
		}
		name.WriteByte(byte(size))
		name.WriteString(label)
	}
	name.WriteByte(0)
	if name.Len() > maxName {
		return "", fmt.Errorf("the host name %q is too long", host)
	}
	return lowerName([]byte(name.String())), nil
}

// lowerName changes only ASCII letters. A length byte is at most 63, so it is no letter.
func lowerName(name []byte) string {
	for i, char := range name {
		if 'A' <= char && char <= 'Z' {
			name[i] = char + ('a' - 'A')
		}
	}
	return string(name)
}

// reader reads a message from start to end. Each method fails instead of reading behind
// the end.
type reader struct {
	message []byte
	offset  int
}

func (r *reader) bytes(count int) ([]byte, error) {
	if count > len(r.message)-r.offset {
		return nil, errShortMessage
	}
	start := r.offset
	r.offset += count
	return r.message[start:r.offset], nil
}

// name reads a name in the form of encodeName and follows its compression pointers.
// Each pointer must go back before the part of the name that contains it. The parts
// therefore move to the start of the message, and the loop ends.
func (r *reader) name() (string, error) {
	var name []byte
	part, limit := *r, r.offset
	end := 0 // the offset behind the name where it stands, 0 until it is known
	for {
		label, target, err := part.label()
		if err != nil {
			return "", err
		}
		if label == nil {
			if target >= limit {
				return "", errors.New("a compression pointer does not go back")
			}
			if end == 0 {
				end = part.offset
			}
			part.offset, limit = target, target
			continue
		}
		name = append(name, label...)
		if len(name) > maxName {
			return "", errors.New("a name is too long")
		}
		if len(label) == 1 { // the root ends the name
			if end == 0 {
				end = part.offset
			}
			r.offset = end
			return lowerName(name), nil
		}
	}
}

// label reads one label with its length byte. For a compression pointer, the label is
// nil and target is the offset where the name continues.
func (r *reader) label() (label []byte, target int, err error) {
	start := r.offset
	size, err := r.bytes(1)
	if err != nil {
		return nil, 0, err
	}
	switch length := int(size[0]); {
	case length <= maxLabel:
		if _, err := r.bytes(length); err != nil {
			return nil, 0, err
		}
		return r.message[start:r.offset], 0, nil
	case length >= pointerMark:
		low, err := r.bytes(1)
		if err != nil {
			return nil, 0, err
		}
		return nil, (length-pointerMark)<<8 | int(low[0]), nil
	default:
		return nil, 0, errors.New("a label has an unknown type")
	}
}
