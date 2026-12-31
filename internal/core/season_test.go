package core_test

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
)

// seasonNames are the six fields in the order in which 1.1.x adds them.
func seasonNames() []string {
	return []string{"currentSeason", "Hash", "StartDate", "EndDate", "nextSeason", "nextStartDate"}
}

func testExpedition(tb testing.TB) core.Expedition {
	tb.Helper()
	e, err := core.ParseExpedition([]byte(
		`{"SeasonId":22,"Hash":12345678901234567890,"StartTimeUTC":1.10,"EndTimeUTC":1e2}`,
	))
	if err != nil {
		tb.Fatal(err)
	}
	return e
}

// validJSON accepts what RFC 8259 calls JSON: UTF-8, and repeated names are possible.
func validJSON(text []byte) bool {
	return utf8.Valid(text) &&
		jsontext.Value(text).IsValid(jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))
}

const allSix = `"currentSeason":22,"Hash":12345678901234567890,"StartDate":1.10,"EndDate":1e2,"nextSeason":0,"nextStartDate":0`

// AC-10 and AC-29: the wanted text is written out, so every other byte is compared.
func TestPatchSeasonData(t *testing.T) {
	tests := []struct{ name, body, want string }{
		{
			"all fields, other bytes stay",
			"\r\n{ \"id\" : 76561198000000001234 ,\"r\":1.10,\"e\":1e2, \"n\":\"\\u00e9\\/é\",\n" +
				" \"settings\":\t{\"a\":[ 1, 2 ], \"seasonData\" : { \"nextStartDate\" : 9 , \"x\":1.0,\"currentSeason\": 1,\n" +
				"  \"Hash\":\"old\" ,\"StartDate\":{\"Hash\":1},\"EndDate\" :null, \"nextSeason\":[1, 2] } , \"z\":-0 } }\n ",
			"\r\n{ \"id\" : 76561198000000001234 ,\"r\":1.10,\"e\":1e2, \"n\":\"\\u00e9\\/é\",\n" +
				" \"settings\":\t{\"a\":[ 1, 2 ], \"seasonData\" : { \"nextStartDate\" : 0 , \"x\":1.0,\"currentSeason\": 22,\n" +
				"  \"Hash\":12345678901234567890 ,\"StartDate\":1.10,\"EndDate\" :1e2, \"nextSeason\":0 } , \"z\":-0 } }\n ",
		},
		{
			"escaped names",
			`{"s\u0065ttings":{"season\u0044ata":{"\u0048ash":1,"currentSeason":1,"StartDate":1,"EndDate":1,"nextSeason":1,"nextStartDate":1}}}`,
			`{"s\u0065ttings":{"season\u0044ata":{"\u0048ash":12345678901234567890,"currentSeason":22,"StartDate":1.10,"EndDate":1e2,"nextSeason":0,"nextStartDate":0}}}`,
		},
		{
			"missing fields are added after the last one",
			"{\"settings\":{\"seasonData\":{\"Hash\":1, \"x\":2 \n}}}",
			"{\"settings\":{\"seasonData\":{\"Hash\":12345678901234567890, \"x\":2," +
				"\"currentSeason\":22,\"StartDate\":1.10,\"EndDate\":1e2,\"nextSeason\":0,\"nextStartDate\":0 \n}}}",
		},
		{
			"all fields are missing",
			`{"settings":{"seasonData":{"x":{}}}}`,
			`{"settings":{"seasonData":{"x":{},` + allSix + `}}}`,
		},
		{
			"each copy of a repeated field",
			`{"settings":{"seasonData":{"Hash":1,` + allSix + `,"Hash":2}}}`,
			`{"settings":{"seasonData":{"Hash":12345678901234567890,` + allSix + `,"Hash":12345678901234567890}}}`,
		},
		{
			"each copy of repeated objects",
			`{"settings":{"seasonData":{"x":1},"seasonData":{"y":1}},"settings":{"seasonData":{"z":1}}}`,
			`{"settings":{"seasonData":{"x":1,` + allSix + `},"seasonData":{"y":1,` + allSix + `}},"settings":{"seasonData":{"z":1,` + allSix + `}}}`,
		},
		{
			"equal names in other places stay",
			`{"Hash":1,"seasonData":{"Hash":1},"settings":{"Hash":1,"x":{"seasonData":{"Hash":1}},"seasonData":{"hash":1,"x":{"Hash":1}}}}`,
			`{"Hash":1,"seasonData":{"Hash":1},"settings":{"Hash":1,"x":{"seasonData":{"Hash":1}},"seasonData":{"hash":1,"x":{"Hash":1},` + allSix + `}}}`,
		},
		{
			"byte order mark stays",
			bom + `{"settings":{"seasonData":{"Hash":1}}}`,
			bom + `{"settings":{"seasonData":{"Hash":12345678901234567890,"currentSeason":22,"StartDate":1.10,"EndDate":1e2,"nextSeason":0,"nextStartDate":0}}}`,
		},
		{
			"half of a surrogate pair in a player name, as in 1.1.x",
			`{"name":"\ud83d","settings":{"seasonData":{` + allSix + `}}}`,
			`{"name":"\ud83d","settings":{"seasonData":{` + allSix + `}}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := []byte(tt.body)
			got, err := core.PatchSeasonData(body, testExpedition(t))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
			if string(body) != tt.body {
				t.Errorf("the input changed to %q", body)
			}
		})
	}
}

// AC-10: the caller sends the original answer and warns with the reason.
func TestPatchSeasonDataRefuses(t *testing.T) {
	tests := []struct {
		name, body string
		want       error
		reason     string
	}{
		{"empty", "", core.ErrNotJSON, "it is not JSON: it is empty"},
		{"HTML", "<html>", core.ErrNotJSON, "it is not JSON: line 1: invalid character '<' at start of value"},
		{"cut off", `{"settings":{"seasonData":{"Hash":1}}`, core.ErrNotJSON, "it is not JSON: line 1: unexpected EOF"},
		{"text after the value", `{"settings":{"seasonData":{"Hash":1}}}x`, core.ErrNotJSON, "it is not JSON: line 1: invalid character 'x' at start of value"},
		{"not UTF-8", "{\"n\":\"\xe9\",\"settings\":{\"seasonData\":{\"Hash\":1}}}", core.ErrNotJSON, "it is not JSON: it is not UTF-8 text"},
		{"array", `[]`, core.ErrNotObject, "it is not a JSON object"},
		{"no settings", `{"error":"x"}`, core.ErrNoSeasonData, "it has no season data: settings is missing"},
		{"settings is null", `{"settings":null}`, core.ErrNoSeasonData, "it has no season data: settings is not an object"},
		{"no seasonData", `{"settings":{}}`, core.ErrNoSeasonData, "it has no season data: seasonData is missing"},
		{"seasonData is null", `{"settings":{"seasonData":null}}`, core.ErrNoSeasonData, "it has no season data: seasonData is not an object"},
		{"seasonData is an array", `{"settings":{"seasonData":[{"Hash":1}]}}`, core.ErrNoSeasonData, "it has no season data: seasonData is not an object"},
		{"seasonData is empty, as in 1.1.x", `{"settings":{"seasonData":{ }}}`, core.ErrNoSeasonData, "it has no season data: seasonData is empty"},
		{"one copy cannot be patched", `{"settings":{"seasonData":{"Hash":1}},"settings":null}`, core.ErrNoSeasonData, "it has no season data: settings is not an object"},
		{"one copy has none", `{"settings":{"seasonData":{"Hash":1}},"settings":{}}`, core.ErrNoSeasonData, "it has no season data: seasonData is missing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := core.PatchSeasonData([]byte(tt.body), testExpedition(t))
			if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
			if err.Error() != tt.reason {
				t.Errorf("reason = %q, want %q", err, tt.reason)
			}
			if got != nil {
				t.Errorf("a refused body gave %q", got)
			}
		})
	}
}

func TestPatchSeasonDataNeedsACheckedExpedition(t *testing.T) {
	broken := testExpedition(t)
	broken.EndTimeUTC = jsontext.Value(`1,"x":2`)
	for name, e := range map[string]core.Expedition{"zero value": {}, "two members": broken} {
		if got, err := core.PatchSeasonData([]byte(`{"settings":{"seasonData":{"x":1}}}`), e); err == nil {
			t.Errorf("%s: patched to %s", name, got)
		}
	}
}

// Many copies of one field times a long value must not fill the memory.
func TestPatchSeasonDataLimitsTheResult(t *testing.T) {
	e := testExpedition(t)
	e.Hash = jsontext.Value(`"` + strings.Repeat("x", 1<<20) + `"`)
	copies := func(n int) []byte {
		return []byte(`{"settings":{"seasonData":{` + strings.Repeat(`"Hash":1,`, n) + `"x":1}}}`)
	}
	if _, err := core.PatchSeasonData(copies(19), e); err != nil {
		t.Errorf("19 MiB: %v", err)
	}
	if _, err := core.PatchSeasonData(copies(21), e); !errors.Is(err, core.ErrPatchTooLarge) {
		t.Errorf("21 MiB: error = %v", err)
	}
}

func FuzzPatchSeasonData(f *testing.F) {
	for _, seed := range []string{
		"", "null", "{", `{"settings":{"seasonData":{}}}`, `{"settings":{"seasonData":{"Hash":1}}}`,
		`{"settings":{"seasonData":{` + allSix + `}}}`, bom + `{"settings":{"seasonData":{"x":[ ] } } }`,
		`{"settings":{"seasonData":{"x":1},"seasonData":{"Hash":1,"Hash":2}},"settings":{"seasonData":{"y":1}}}`,
		`{"settings":{"seasonData":{"Hash":1}},"settings":7}`, `{"s\u0065ttings":{"seasonData":{"\u0048ash":"\ud83d"}}}`,
	} {
		f.Add([]byte(seed))
	}
	e := testExpedition(f)
	f.Fuzz(func(t *testing.T, body []byte) {
		patched, err := core.PatchSeasonData(body, e)
		if err != nil {
			if patched != nil {
				t.Fatal("an error and a result")
			}
			return
		}
		text := bytes.TrimPrefix(patched, []byte(bom))
		if !validJSON(text) {
			t.Fatalf("%q is not JSON", patched)
		}
		before, _ := leaves(t, bytes.TrimPrefix(body, []byte(bom)))
		after, season := leaves(t, text)
		if !slices.Equal(before, after) {
			t.Errorf("other values changed:\n%q\n%q", before, after)
		}
		want := []string{"22", "12345678901234567890", "1.10", "1e2", "0", "0"}
		for i, name := range seasonNames() {
			got := season["/settings/seasonData/"+name]
			if len(got) == 0 || slices.ContainsFunc(got, func(v string) bool { return v != want[i] }) {
				t.Errorf("%s = %q, want only %s", name, got, want[i])
			}
		}
		if again, err := core.PatchSeasonData(patched, e); err != nil || !bytes.Equal(again, patched) {
			t.Errorf("a second patch gives %q, %v", again, err)
		}
	})
}

// leaves walks the text token by token, which the program does not do. It returns the
// values of the six fields by path, and everything else as "path token".
func leaves(t *testing.T, text []byte) (other []string, season map[string][]string) {
	t.Helper()
	season = map[string][]string{}
	d := jsontext.NewDecoder(bytes.NewReader(text), jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))
	paths := map[string]bool{}
	for _, name := range seasonNames() {
		paths["/settings/seasonData/"+name] = true
	}
	for {
		d.PeekKind()
		token, err := d.ReadToken()
		if errors.Is(err, io.EOF) {
			return other, season
		}
		if err != nil {
			t.Fatal(err)
		}
		path := string(d.StackPointer())
		_, count := d.StackIndex(d.StackDepth())
		isName := token.Kind() == jsontext.KindString && count%2 == 1 && objectLevel(d)
		if !paths[path] {
			other = append(other, path+" "+token.String())
			continue
		}
		if isName {
			value, err := d.ReadValue()
			if err != nil {
				t.Fatal(err)
			}
			season[path] = append(season[path], string(value))
		}
	}
}

func objectLevel(d *jsontext.Decoder) bool {
	kind, _ := d.StackIndex(d.StackDepth())
	return kind == jsontext.KindBeginObject
}
