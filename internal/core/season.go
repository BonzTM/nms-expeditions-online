package core

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
)

// maxPatchedSize fits the largest body and the largest expedition together. Only an
// answer that repeats a field many times can reach it.
const maxPatchedSize = 2 * MaxExpeditionSize

// The reasons why an answer cannot be patched, with ErrNotJSON and ErrNotObject.
var (
	ErrNoSeasonData  = errors.New("it has no season data")
	ErrPatchTooLarge = errors.New("it is too large with the season data")
)

// seasonField is a member of settings.seasonData and its new value.
type seasonField struct {
	name   string
	value  jsontext.Value
	member []byte // the text that adds the field after another one
}

// edit replaces a part of a text. An empty part inserts. Edits share the bytes of a
// seasonField, so many of them need little memory before applyEdits checks the size.
type edit struct {
	at   span
	text []byte
}

// PatchSeasonData returns the decoded body of a /Steam answer with the season of the
// expedition in settings.seasonData. Only the values of the six fields change. A missing
// field is added after the last member, as in 1.1.x.
//
// If a name is repeated, each copy gets the value, so it does not matter which one the
// game reads. For the same reason each copy of settings and seasonData must be an object
// with members. Otherwise nothing is patched.
//
// After an error the caller sends the original answer. The error text completes a
// sentence about the answer and has no content of it apart from one character. The
// caller limits the size of the body.
func PatchSeasonData(body []byte, expedition Expedition) ([]byte, error) {
	fields, err := seasonFields(expedition)
	if err != nil {
		return nil, err
	}
	text := trimByteOrderMark(body)
	root, err := rootObject(text)
	if err != nil {
		return nil, err
	}
	settings, err := objectsNamed(text, []span{root}, "settings")
	if err != nil {
		return nil, err
	}
	seasons, err := objectsNamed(text, settings, "seasonData")
	if err != nil {
		return nil, err
	}
	var edits []edit
	for _, season := range seasons {
		if edits, err = appendFieldEdits(edits, text, season, fields); err != nil {
			return nil, err
		}
	}
	mark := body[:len(body)-len(text)]
	return applyEdits(mark, text, edits)
}

// seasonFields returns the new values in the order in which 1.1.x adds missing fields.
func seasonFields(e Expedition) ([]seasonField, error) {
	fields := []seasonField{
		{name: "currentSeason", value: e.SeasonID},
		{name: "Hash", value: e.Hash},
		{name: "StartDate", value: e.StartTimeUTC},
		{name: "EndDate", value: e.EndTimeUTC},
		{name: "nextSeason", value: jsontext.Value("0")},
		{name: "nextStartDate", value: jsontext.Value("0")},
	}
	for i, field := range fields {
		if !field.value.IsValid(jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true)) {
			return nil, fmt.Errorf("the expedition has no valid value for %s", field.name)
		}
		fields[i].member = append([]byte(`,"`+field.name+`":`), field.value...)
	}
	return fields, nil
}

// objectsNamed returns each member with this name. Every parent must have one, and each
// must be an object.
func objectsNamed(text []byte, parents []span, name string) ([]span, error) {
	var found []span
	for _, parent := range parents {
		before := len(found)
		err := visitMembers(text, parent, func(member string, value span) error {
			if member != name {
				return nil
			}
			if !isObject(text, value) {
				return fmt.Errorf("%w: %s is not an object", ErrNoSeasonData, name)
			}
			found = append(found, value)
			return nil
		})
		if err != nil {
			return nil, err
		}
		if len(found) == before {
			return nil, fmt.Errorf("%w: %s is missing", ErrNoSeasonData, name)
		}
	}
	return found, nil
}

// appendFieldEdits adds the changes for one seasonData object, in the order of the text.
func appendFieldEdits(edits []edit, text []byte, season span, fields []seasonField) ([]edit, error) {
	seen := make([]bool, len(fields))
	lastEnd := 0
	err := visitMembers(text, season, func(name string, value span) error {
		lastEnd = value.end
		i := slices.IndexFunc(fields, func(f seasonField) bool { return f.name == name })
		if i >= 0 {
			seen[i] = true
			edits = append(edits, edit{value, fields[i].value})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if lastEnd == 0 {
		return nil, fmt.Errorf("%w: seasonData is empty", ErrNoSeasonData)
	}
	for i, field := range fields {
		if !seen[i] {
			edits = append(edits, edit{span{lastEnd, lastEnd}, field.member})
		}
	}
	return edits, nil
}

// applyEdits returns prefix and text with the edits. The edits are in the order of the
// text and do not overlap.
func applyEdits(prefix, text []byte, edits []edit) ([]byte, error) {
	size := len(prefix) + len(text)
	for _, e := range edits {
		size += len(e.text) - (e.at.end - e.at.start)
	}
	if size > maxPatchedSize {
		return nil, ErrPatchTooLarge
	}
	result := append(make([]byte, 0, size), prefix...)
	position := 0
	for _, e := range edits {
		result = append(result, text[position:e.at.start]...)
		result = append(result, e.text...)
		position = e.at.end
	}
	return append(result, text[position:]...), nil
}
