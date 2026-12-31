package core_test

import (
	"encoding/json/jsontext"
	"errors"
	"strings"
	"testing"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
)

const bom = "\xef\xbb\xbf"

// expeditionText is the expedition as one comparable text.
func expeditionText(e core.Expedition) string {
	return strings.Join([]string{
		string(e.SeasonID), string(e.Hash), string(e.StartTimeUTC), string(e.EndTimeUTC), string(e.Body),
	}, " | ")
}

// AC-7 and the /season part of AC-29.
func TestParseExpeditionAccepts(t *testing.T) {
	tests := []struct{ name, file, want string }{
		{
			"all fields",
			`{"SeasonId":22,"Hash":5,"StartTimeUTC":1000,"EndTimeUTC":2000}`,
			`22 | 5 | 1000 | 2000 | {"SeasonId":22,"Hash":5,"StartTimeUTC":1000,"EndTimeUTC":2000}`,
		},
		{"defaults of 1.1.x", `{"SeasonId":1}`, `1 | 99999999 | 0 | 0 | {"SeasonId":1}`},
		{"byte order mark", bom + `{"SeasonId":1}`, `1 | 99999999 | 0 | 0 | {"SeasonId":1}`},
		{"white space around", "\r\n\t {\"SeasonId\":1} \r\n", `1 | 99999999 | 0 | 0 | {"SeasonId":1}`},
		{
			"white space only between tokens goes",
			"{\r\n  \"SeasonId\" : 1 ,\r\n\t\"Name\": \" a  b \",\n \"L\": [ 1, 2 ]\n}",
			`1 | 99999999 | 0 | 0 | {"SeasonId":1,"Name":" a  b ","L":[1,2]}`,
		},
		{
			"numbers and strings keep their text",
			`{"SeasonId":123456789012345678901234567890,"A":1.10,"B":1e2,"C":"\u00e9\/é","D":-0}`,
			`123456789012345678901234567890 | 99999999 | 0 | 0 | ` +
				`{"SeasonId":123456789012345678901234567890,"A":1.10,"B":1e2,"C":"\u00e9\/é","D":-0}`,
		},
		{"negative and zero", `{"SeasonId":-1,"Hash":0}`, `-1 | 0 | 0 | 0 | {"SeasonId":-1,"Hash":0}`},
		{"escaped name", `{"Season\u0049d":7}`, `7 | 99999999 | 0 | 0 | {"Season\u0049d":7}`},
		{
			"other fields have any type, as in 1.1.x",
			`{"SeasonId":1,"Hash":"a b","StartTimeUTC":null,"EndTimeUTC":[ 1 ]}`,
			`1 | "a b" | null | [1] | {"SeasonId":1,"Hash":"a b","StartTimeUTC":null,"EndTimeUTC":[1]}`,
		},
		{
			"nested names do not count",
			`{"X":{"SeasonId":true,"Hash":3},"SeasonId":1}`,
			`1 | 99999999 | 0 | 0 | {"X":{"SeasonId":true,"Hash":3},"SeasonId":1}`,
		},
		{
			"other repeated names stay",
			`{"SeasonId":1,"X":1,"X":2}`,
			`1 | 99999999 | 0 | 0 | {"SeasonId":1,"X":1,"X":2}`,
		},
		{
			"half of a surrogate pair, as in 1.1.x",
			`{"SeasonId":1,"X":"\ud83d"}`,
			`1 | 99999999 | 0 | 0 | {"SeasonId":1,"X":"\ud83d"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := []byte(tt.file)
			got, err := core.ParseExpedition(file)
			if err != nil {
				t.Fatal(err)
			}
			if expeditionText(got) != tt.want {
				t.Errorf("got  %s\nwant %s", expeditionText(got), tt.want)
			}
			if string(file) != tt.file {
				t.Errorf("the input changed to %q", file)
			}
		})
	}
}

// AC-7: each refusal has its own reason. The text is what the player sees.
func TestParseExpeditionRefuses(t *testing.T) {
	tests := []struct {
		name, file string
		want       error
		reason     string
	}{
		{"empty", "", core.ErrNotJSON, "it is not JSON: it is empty"},
		{"only a byte order mark", bom, core.ErrNotJSON, "it is not JSON: it is empty"},
		{"two byte order marks", bom + bom + `{"SeasonId":1}`, core.ErrNotJSON, "it is not JSON: line 1: invalid character '\\ufeff' at start of value"},
		{"text", "hello", core.ErrNotJSON, "it is not JSON: line 1: invalid character 'h' at start of value"},
		{"error on line 3", "{\n\"SeasonId\":1,\n}", core.ErrNotJSON, "it is not JSON: line 3: invalid character '}' at start of string (expecting '\"')"},
		{"cut off", "{\n\"SeasonId\":1", core.ErrNotJSON, "it is not JSON: line 2: unexpected EOF"},
		{"control character", "\x1b[2J", core.ErrNotJSON, "it is not JSON: line 1: invalid character '\\x1b' at start of value"},
		{"NaN", `{"SeasonId":1,"X":NaN}`, core.ErrNotJSON, "it is not JSON: line 1: invalid character 'N' at start of value"},
		{"text after the value", `{"SeasonId":1} x`, core.ErrNotJSON, "it is not JSON: line 1: invalid character 'x' at start of value"},
		{"second value", `{"SeasonId":1}{}`, core.ErrNotJSON, "it is not JSON: it has more than one value"},
		{"UTF-16", "\xff\xfe{\x00}\x00", core.ErrNotJSON, "it is not JSON: it is not UTF-8 text"},
		{"Latin-1", "{\"SeasonId\":1,\"X\":\"\xe9\"}", core.ErrNotJSON, "it is not JSON: it is not UTF-8 text"},
		{"too deep", strings.Repeat("[", 20_000), core.ErrNotJSON, "it is not JSON: line 1: exceeded max depth"},
		{"array", `[{"SeasonId":1}]`, core.ErrNotObject, "it is not a JSON object"},
		{"null", `null`, core.ErrNotObject, "it is not a JSON object"},
		{"no SeasonId", `{"Hash":1}`, core.ErrNoSeasonID, "it has no integer SeasonId"},
		{"other case", `{"seasonid":1}`, core.ErrNoSeasonID, "it has no integer SeasonId"},
		{"bool", `{"SeasonId":true}`, core.ErrNoSeasonID, "it has no integer SeasonId"},
		{"null SeasonId", `{"SeasonId":null}`, core.ErrNoSeasonID, "it has no integer SeasonId"},
		{"string", `{"SeasonId":"22"}`, core.ErrNoSeasonID, "it has no integer SeasonId"},
		{"4301 digits", `{"SeasonId":-` + strings.Repeat("1", 4301) + "}", core.ErrLongSeasonID, "its SeasonId has more than 4300 digits"},
		{"fraction", `{"SeasonId":1.0}`, core.ErrNoSeasonID, "it has no integer SeasonId"},
		{"exponent", `{"SeasonId":1e2}`, core.ErrNoSeasonID, "it has no integer SeasonId"},
		{"capital exponent", `{"SeasonId":1E2}`, core.ErrNoSeasonID, "it has no integer SeasonId"},
		{"repeated SeasonId", `{"SeasonId":1,"SeasonId":2}`, core.ErrRepeatedName, "it has a name more than once: SeasonId"},
		{"repeated with an escape", `{"Hash":1,"SeasonId":1,"H\u0061sh":1}`, core.ErrRepeatedName, "it has a name more than once: Hash"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := core.ParseExpedition([]byte(tt.file))
			if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
			if err.Error() != tt.reason {
				t.Errorf("reason = %q, want %q", err, tt.reason)
			}
			if got.Body != nil || got.SeasonID != nil {
				t.Errorf("a refused file gave %s", expeditionText(got))
			}
		})
	}
}

func TestParseExpeditionLimitsTheSize(t *testing.T) {
	const valid = `{"SeasonId":1}`
	file := []byte(valid + strings.Repeat(" ", core.MaxExpeditionSize-len(valid)))
	if _, err := core.ParseExpedition(file); err != nil {
		t.Errorf("a file of exactly the limit: %v", err)
	}
	if _, err := core.ParseExpedition(append(file, ' ')); !errors.Is(err, core.ErrExpeditionTooLarge) {
		t.Errorf("one byte over the limit: error = %v", err)
	}
}

func FuzzParseExpedition(f *testing.F) {
	for _, seed := range []string{
		"", bom, "{}", "[", `{"SeasonId":1}`, bom + "{ \"SeasonId\" : 1 ,\n\"Hash\": [ 1 ] }",
		`{"SeasonId":1.0}`, `{"SeasonId":1,"SeasonId":1}`, `{"SeasonId":1}{`, "{\"SeasonId\":1,\"X\":\"\xff\"}",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, file []byte) {
		first, err := core.ParseExpedition(file)
		if err != nil {
			return
		}
		for _, value := range []jsontext.Value{first.SeasonID, first.Hash, first.StartTimeUTC, first.EndTimeUTC, first.Body} {
			if !validJSON(value) {
				t.Fatalf("%q is not JSON", value)
			}
		}
		second, err := core.ParseExpedition(first.Body)
		if err != nil || expeditionText(second) != expeditionText(first) {
			t.Errorf("the body of %q gives another expedition: %v", file, err)
		}
	})
}

// 1.1.3 accepts such a number, also far above 64 bits. Python refuses one more digit.
func TestLongestSeasonID(t *testing.T) {
	id := "-" + strings.Repeat("1", 4300)
	got, err := core.ParseExpedition([]byte(`{"SeasonId":` + id + "}"))
	if err != nil || got.SeasonID.String() != id {
		t.Errorf("ParseExpedition = %d characters, %v", len(got.SeasonID), err)
	}
}
