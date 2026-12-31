package dns

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

const (
	testID   = 0xBEEF
	testHost = "a.example.com"
	// The question starts after the header, so this pointer names testHost.
	pointerToQuestion = "\xc0\x0c"
	// The test query is 31 bytes long, so the first answer starts there.
	firstAnswer = 31
)

// rawQuery is the message of RFC 1035 section 4.1 for testHost, written by hand.
var rawQuery = []byte("\xbe\xef\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00" +
	"\x01a\x07example\x03com\x00" + "\x00\x01\x00\x01")

func testQuery(tb testing.TB) query {
	tb.Helper()
	name, err := encodeName(testHost)
	if err != nil {
		tb.Fatal(err)
	}
	return query{id: testID, name: name}
}

// answerTo turns a query into its reply with the given answer records.
func answerTo(request []byte, records ...string) []byte {
	reply := slices.Clone(request)
	reply[2], reply[3] = 0x81, 0x80
	binary.BigEndian.PutUint16(reply[6:], uint16(len(records)))
	for _, item := range records {
		reply = append(reply, item...)
	}
	return reply
}

func record(owner string, kind, class uint16, data string) string {
	out := []byte(owner)
	out = binary.BigEndian.AppendUint16(out, kind)
	out = binary.BigEndian.AppendUint16(out, class)
	out = binary.BigEndian.AppendUint32(out, 60)
	out = binary.BigEndian.AppendUint16(out, uint16(len(data)))
	return string(append(out, data...))
}

func recordA(owner, address string) string {
	return record(owner, 1, 1, string(netip.MustParseAddr(address).AsSlice()))
}

func recordCNAME(owner, target string) string { return record(owner, 5, 1, target) }

func edited(message []byte, offset int, value byte) []byte {
	message = slices.Clone(message)
	message[offset] = value
	return message
}

func TestQueryBytes(t *testing.T) {
	if got := testQuery(t).encode(); !bytes.Equal(got, rawQuery) {
		t.Errorf("query = %q, want %q", got, rawQuery)
	}
}

func TestEncodeNameRefusesInvalidNames(t *testing.T) {
	label := strings.Repeat("x", 63)
	long := strings.Join([]string{label, label, label, label}, ".")
	for _, host := range []string{"", ".", "a..b", "a.", label + "x.com", long} {
		if name, err := encodeName(host); err == nil {
			t.Errorf("encodeName(%q) = %q, want an error", host, name)
		}
	}
	// 3 labels of 64 bytes, one of 62 and the root give the limit of 255.
	if _, err := encodeName(long[:len(long)-2]); err != nil {
		t.Errorf("a name of 255 bytes is refused: %v", err)
	}
}

func TestParseReplyAccepts(t *testing.T) {
	good := recordA(pointerToQuestion, "203.0.113.7")
	upper := bytes.Replace(rawQuery, []byte("example"), []byte("eXaMPLe"), 1)
	tests := map[string][]byte{
		"one address":         answerTo(rawQuery, good),
		"name in mixed case":  answerTo(upper, good),
		"uncompressed owner":  answerTo(rawQuery, recordA("\x01A\x07example\x03com\x00", "203.0.113.7")),
		"first of two":        answerTo(rawQuery, good, recordA(pointerToQuestion, "203.0.113.8")),
		"after loopback":      answerTo(rawQuery, recordA(pointerToQuestion, "127.0.0.1"), good),
		"after another type":  answerTo(rawQuery, record(pointerToQuestion, 16, 1, "\x01t"), good),
		"after another class": answerTo(rawQuery, record(pointerToQuestion, 1, 3, "\xcb\x00\x71\x09"), good),
		"after another owner": answerTo(rawQuery, recordA("\x01b\x00", "203.0.113.9"), good),
		// The first owner points to the byte 1 before it. That label contains half of the
		// pointer, and the next label has 30 bytes and contains the second record.
		"owner that runs over its pointer": append(answerTo(rawQuery,
			recordA("\xc0\x1e", "203.0.113.9"), good), 0),
		"data after the reply": append(answerTo(rawQuery, good), 0, 1, 2),
		"behind two CNAME": answerTo(rawQuery,
			recordCNAME(pointerToQuestion, "\x01b\xc0\x0e"), // b.example.com, at offset 43
			recordCNAME("\xc0\x2b", "\x01c\x00"),
			recordA("\x01c\x00", "203.0.113.7")),
		"CNAME after its address": answerTo(rawQuery,
			recordA("\x01c\x00", "203.0.113.7"),
			recordCNAME(pointerToQuestion, "\x01c\x00")),
	}
	for name, reply := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := parseReply(reply, testQuery(t))
			if err != nil || got != netip.MustParseAddr("203.0.113.7") {
				t.Errorf("parseReply = %v, %v", got, err)
			}
		})
	}
}

// A foreign reply is ignored: the caller continues to read.
func TestParseReplyIgnoresForeignReplies(t *testing.T) {
	valid := answerTo(rawQuery, recordA(pointerToQuestion, "203.0.113.66"))
	tests := map[string][]byte{
		"empty":               {},
		"short header":        valid[:11],
		"short question":      valid[:20],
		"question type cut":   valid[:firstAnswer-1],
		"wrong ID":            edited(valid, 1, 0xEE),
		"a query":             edited(valid, 2, 0x01),
		"another operation":   edited(valid, 2, 0x89),
		"no question":         edited(valid, 5, 0),
		"two questions":       edited(valid, 5, 2),
		"wrong question name": edited(valid, 13, 'b'),
		"wrong question type": edited(valid, 28, 28),
		"wrong class":         edited(valid, 30, 3),
	}
	for name, reply := range tests {
		t.Run(name, func(t *testing.T) {
			if got, err := parseReply(reply, testQuery(t)); !errors.Is(err, errForeignReply) {
				t.Errorf("parseReply = %v, %v, want errForeignReply", got, err)
			}
		})
	}
}

// These replies belong to the query, so the caller stops and asks the next server.
func TestParseReplyRefuses(t *testing.T) {
	valid := answerTo(rawQuery, recordA(pointerToQuestion, "203.0.113.66"))
	good := recordA(pointerToQuestion, "203.0.113.66")
	long := strings.Repeat("\x3f"+strings.Repeat("x", 63), 4) + "\x00"
	tests := map[string][]byte{
		"truncated flag":        edited(valid, 2, 0x83),
		"server failure":        edited(valid, 3, 0x82),
		"no answer":             answerTo(rawQuery),
		"loopback":              answerTo(rawQuery, recordA(pointerToQuestion, "127.0.0.1")),
		"other loopback":        answerTo(rawQuery, recordA(pointerToQuestion, "127.8.9.1")),
		"unspecified":           answerTo(rawQuery, recordA(pointerToQuestion, "0.0.0.0")),
		"another owner":         answerTo(rawQuery, recordA("\x01b\x00", "203.0.113.66")),
		"CNAME without address": answerTo(rawQuery, recordCNAME(pointerToQuestion, "\x01c\x00")),
		"CNAME loop":            answerTo(rawQuery, recordCNAME(pointerToQuestion, pointerToQuestion)),
		"CNAME data too long":   answerTo(rawQuery, recordCNAME(pointerToQuestion, "\x01c\x00\x00"), good),
		"address of 3 bytes":    answerTo(rawQuery, record(pointerToQuestion, 1, 1, "\xcb\x00\x71")),
		"address of 5 bytes":    answerTo(rawQuery, record(pointerToQuestion, 1, 1, "\xcb\x00\x71\x07\x07")),
		"missing record":        edited(valid, 7, 2),
		"cut after the address": answerTo(rawQuery, good, good[:9]),
		"pointer to itself":     answerTo(rawQuery, recordA("\xc0\x1f", "203.0.113.66")),
		"pointer forward":       answerTo(rawQuery, recordA("\xc0\x21", "203.0.113.66"), good),
		"pointer loop":          answerTo(rawQuery, recordA("\x01b\xc0\x1f", "203.0.113.66")),
		"half a pointer":        answerTo(rawQuery, "\xc0"),
		"reserved label type":   answerTo(rawQuery, recordA("\x40\x00", "203.0.113.66"), good),
		"name over 255 bytes":   answerTo(rawQuery, recordA(long, "203.0.113.66"), good),
	}
	for size := firstAnswer; size < len(valid); size++ {
		tests["cut at "+string(rune('A'+size-firstAnswer))] = valid[:size]
	}
	for name, reply := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := parseReply(reply, testQuery(t))
			if err == nil || errors.Is(err, errForeignReply) || got.IsValid() {
				t.Errorf("parseReply = %v, %v, want an error that ends the wait", got, err)
			}
		})
	}
}

func FuzzParseReply(f *testing.F) {
	good := recordA(pointerToQuestion, "203.0.113.7")
	f.Add(answerTo(rawQuery, good))
	f.Add(answerTo(rawQuery, recordCNAME(pointerToQuestion, "\x01b\xc0\x0e"), recordA("\xc0\x2b", "203.0.113.7")))
	f.Add(answerTo(rawQuery, recordA("\x01b\xc0\x1f", "203.0.113.7")))
	f.Add(answerTo(rawQuery, recordA(pointerToQuestion, "127.0.0.1")))
	f.Add(rawQuery)
	f.Fuzz(func(t *testing.T, reply []byte) {
		address, err := parseReply(reply, testQuery(t))
		if err != nil {
			if address.IsValid() {
				t.Fatalf("an error together with the address %v", address)
			}
			return
		}
		if !address.Is4() || address.IsLoopback() || address.IsUnspecified() {
			t.Fatalf("accepted %v", address)
		}
		if !bytes.Equal(reply[:2], rawQuery[:2]) || !bytes.EqualFold(reply[12:firstAnswer], rawQuery[12:]) {
			t.Fatalf("accepted a reply to another query: %q", reply)
		}
		if !bytes.Contains(reply[firstAnswer:], address.AsSlice()) {
			t.Fatalf("%v is not in the answer: %q", address, reply)
		}
	})
}
