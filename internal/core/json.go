package core

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

// The reasons that an expedition file and an answer of the game server share.
var (
	ErrNotJSON   = errors.New("it is not JSON")
	ErrNotObject = errors.New("it is not a JSON object")
)

// span is the part of a text from start to end. The byte at end is not in it.
type span struct{ start, end int }

func trimByteOrderMark(text []byte) []byte {
	return bytes.TrimPrefix(text, []byte("\xef\xbb\xbf"))
}

// newDecoder accepts what 1.1.x accepts: repeated names, and half of a surrogate pair
// such as "\ud83d", which a cut player name can contain. rootObject refuses the invalid
// UTF-8 that the second option also allows.
func newDecoder(text []byte) *jsontext.Decoder {
	return jsontext.NewDecoder(bytes.NewBuffer(text),
		jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))
}

// rootObject checks the whole text and returns the place of its only value, an object.
func rootObject(text []byte) (span, error) {
	if !utf8.Valid(text) {
		return span{}, fmt.Errorf("%w: it is not UTF-8 text", ErrNotJSON)
	}
	decoder := newDecoder(text)
	value, err := decoder.ReadValue()
	if err != nil {
		return span{}, syntaxError(text, err)
	}
	end := int(decoder.InputOffset())
	root := span{end - len(value), end}
	if _, err = decoder.ReadToken(); err == nil {
		return span{}, fmt.Errorf("%w: it has more than one value", ErrNotJSON)
	} else if !errors.Is(err, io.EOF) {
		return span{}, syntaxError(text, err)
	}
	if !isObject(text, root) {
		return span{}, ErrNotObject
	}
	return root, nil
}

// syntaxError names the line. It leaves out the path that jsontext reports, because an
// answer of the game server can have private names in it.
func syntaxError(text []byte, err error) error {
	if errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: it is empty", ErrNotJSON)
	}
	syntax, ok := errors.AsType[*jsontext.SyntacticError](err)
	if !ok {
		return fmt.Errorf("%w: %w", ErrNotJSON, err)
	}
	line := 1 + bytes.Count(text[:syntax.ByteOffset], []byte("\n"))
	return fmt.Errorf("%w: line %d: %w", ErrNotJSON, line, syntax.Err)
}

func isObject(text []byte, value span) bool {
	return text[value.start] == '{'
}

// visitMembers calls visit for each member of an object, in the order of the text. The
// name has no escapes.
func visitMembers(text []byte, object span, visit func(name string, value span) error) error {
	decoder := newDecoder(text[object.start:object.end])
	if _, err := decoder.ReadToken(); err != nil {
		return err
	}
	for decoder.PeekKind() != jsontext.KindEndObject {
		token, err := decoder.ReadToken()
		if err != nil {
			return err
		}
		name := token.String()
		value, err := decoder.ReadValue()
		if err != nil {
			return err
		}
		end := object.start + int(decoder.InputOffset())
		if err := visit(name, span{end - len(value), end}); err != nil {
			return err
		}
	}
	return nil
}
