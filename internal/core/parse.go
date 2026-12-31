package core

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
)

// MaxExpeditionSize is the largest expedition file in bytes. It equals the limit of the
// proxy for a body. A caller must not read more than one byte over it.
const MaxExpeditionSize = 10 << 20

// maxSeasonIDDigits is the limit of 1.1.x, which has it from Python. A shorter number is
// accepted there, also when it does not fit in 64 bits.
const maxSeasonIDDigits = 4300

// The reasons to refuse an expedition file, with ErrNotJSON and ErrNotObject.
var (
	ErrExpeditionTooLarge = errors.New("it is larger than 10 MiB")
	ErrNoSeasonID         = errors.New("it has no integer SeasonId")
	ErrLongSeasonID       = errors.New("its SeasonId has more than 4300 digits")
	ErrRepeatedName       = errors.New("it has a name more than once")
)

// ParseExpedition checks an expedition file. The error text completes a sentence about
// the file, such as "it has no integer SeasonId".
//
// A file that repeats SeasonId, Hash, StartTimeUTC or EndTimeUTC is refused. The game
// receives the text of the file, and nobody knows which of two values it takes.
func ParseExpedition(file []byte) (Expedition, error) {
	if len(file) > MaxExpeditionSize {
		return Expedition{}, ErrExpeditionTooLarge
	}
	text := trimByteOrderMark(file)
	root, err := rootObject(text)
	if err != nil {
		return Expedition{}, err
	}
	body := jsontext.Value(bytes.Clone(text[root.start:root.end]))
	if err := body.Compact(); err != nil {
		return Expedition{}, fmt.Errorf("%w: %w", ErrNotJSON, err)
	}
	return expeditionOf(body)
}

// expeditionOf reads the four values from a checked object without white space.
func expeditionOf(body []byte) (Expedition, error) {
	values := map[string]jsontext.Value{"SeasonId": nil, "Hash": nil, "StartTimeUTC": nil, "EndTimeUTC": nil}
	err := visitMembers(body, span{0, len(body)}, func(name string, value span) error {
		known, ok := values[name]
		if !ok {
			return nil
		}
		if known != nil {
			return fmt.Errorf("%w: %s", ErrRepeatedName, name)
		}
		values[name] = bytes.Clone(body[value.start:value.end])
		return nil
	})
	if err != nil {
		return Expedition{}, err
	}
	if !isInteger(values["SeasonId"]) {
		return Expedition{}, ErrNoSeasonID
	}
	if len(bytes.TrimPrefix(values["SeasonId"], []byte("-"))) > maxSeasonIDDigits {
		return Expedition{}, ErrLongSeasonID
	}
	return Expedition{
		SeasonID:     values["SeasonId"],
		Hash:         valueOr(values["Hash"], "99999999"),
		StartTimeUTC: valueOr(values["StartTimeUTC"], "0"),
		EndTimeUTC:   valueOr(values["EndTimeUTC"], "0"),
		Body:         body,
	}, nil
}

// isInteger is the rule of 1.1.x: 1.0 and 1e2 are not integers.
func isInteger(value jsontext.Value) bool {
	return value.Kind() == jsontext.KindNumber && !bytes.ContainsAny(value, ".eE")
}

func valueOr(value jsontext.Value, fallback string) jsontext.Value {
	if value == nil {
		return jsontext.Value(fallback)
	}
	return value
}
