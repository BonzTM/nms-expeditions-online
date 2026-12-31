package hostsblock_test

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/BonzTM/nms-expeditions-online/internal/core/hostsblock"
)

// The block is written out, because 1.1.x must be able to remove it (AC-30).
const (
	startLine = "# NMS-EXPEDITIONS-ONLINE-START\n"
	endMarker = "# NMS-EXPEDITIONS-ONLINE-END"
	endLine   = endMarker + "\n"
	entries   = "127.0.0.1 merged-nms-auth.nomanssky.com\n" +
		"127.0.0.1 merged-nms-static.nomanssky.com\n" +
		"127.0.0.1 merged-nms-discovery.nomanssky.com\n" +
		"127.0.0.1 merged-nms-contentreport.nomanssky.com\n"
	block  = startLine + entries + endLine
	user   = "127.0.0.1 localhost\n"
	after  = "10.0.0.5 nas\n"
	joined = "10.0.0.9 pc\n"
)

func crlf(text string) string { return strings.ReplaceAll(text, "\n", "\r\n") }

func mustAdd(t *testing.T, content string) string {
	t.Helper()
	input := []byte(content)
	got, err := hostsblock.Add(input, hostsblock.LF)
	if err != nil {
		t.Fatalf("Add(%q): %v", content, err)
	}
	if string(input) != content {
		t.Fatalf("Add changed its input to %q", input)
	}
	return string(got)
}

func mustRemove(t *testing.T, content string) string {
	t.Helper()
	input := []byte(content)
	got, err := hostsblock.Remove(input)
	if err != nil {
		t.Fatalf("Remove(%q): %v", content, err)
	}
	if string(input) != content {
		t.Fatalf("Remove changed its input to %q", input)
	}
	return string(got)
}

// AC-1: the exact text after an install, and every byte back after the uninstall.
func TestAddThenRemove(t *testing.T) {
	noFinalNewline := strings.TrimSuffix(block, "\n")
	tests := []struct{ name, original, installed string }{
		{"LF", user, user + block},
		{"CRLF", "# x\r\n", "# x\r\n" + crlf(block)},
		{"LF without a final newline", "# x\n# y", "# x\n# y\n" + noFinalNewline},
		{"CRLF without a final newline", "# x\r\n# y", "# x\r\n# y\r\n" + crlf(noFinalNewline)},
		{"one line without a newline", "127.0.0.1 localhost", user + noFinalNewline},
		{"not UTF-8", "# caf\xe9 \xff\x81\n" + user, "# caf\xe9 \xff\x81\n" + user + block},
		{"byte order mark", "\xef\xbb\xbf# bom\r\n", "\xef\xbb\xbf# bom\r\n" + crlf(block)},
		{"blank lines at the end", user + "\n\n\n", user + "\n\n\n" + block},
		{"empty", "", block},
		{"one newline", "\n", "\n" + block},
		{"mixed line endings, the last one counts", "# a\r\n# b\n# c\r\n# d\r", "# a\r\n# b\n# c\r\n# d\r\r\n" + crlf(noFinalNewline)},
		{"mixed line endings, LF is last", "# a\r\n# b\n", "# a\r\n# b\n" + block},
		{"a lone CR is no line ending", "# a\r# b", "# a\r# b\n" + noFinalNewline},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			installed := mustAdd(t, tt.original)
			if installed != tt.installed {
				t.Errorf("installed = %q\nwant %q", installed, tt.installed)
			}
			if !hostsblock.Complete([]byte(installed)) {
				t.Error("the block is not complete after the install")
			}
			if again := mustAdd(t, installed); again != installed {
				t.Errorf("a second install changed the text to %q", again)
			}
			if removed := mustRemove(t, installed); removed != tt.original {
				t.Errorf("removed = %q\nwant %q", removed, tt.original)
			}
		})
	}
}

func TestAddUsesTheDefaultNewlineOnlyWithoutLineEndings(t *testing.T) {
	tests := []struct{ name, content, want string }{
		{"empty", "", crlf(block)},
		{"one line", "# x", "# x\r\n" + crlf(strings.TrimSuffix(block, "\n"))},
		{"LF file", "# x\n", "# x\n" + block},
	}
	for _, tt := range tests {
		got, err := hostsblock.Add([]byte(tt.content), hostsblock.CRLF)
		if err != nil || string(got) != tt.want {
			t.Errorf("%s: got %q, %v\nwant %q", tt.name, got, err, tt.want)
		}
	}
}

// AC-1: lines after the block belong to the user.
func TestRemoveKeepsLinesAfterTheBlock(t *testing.T) {
	for _, rest := range []string{after, "\n\n# end\n\n", "10.0.0.5 nas"} {
		if got := mustRemove(t, user+block+rest); got != user+rest {
			t.Errorf("got %q, want %q", got, user+rest)
		}
	}
	if got := mustRemove(t, user); got != user {
		t.Errorf("without a block: got %q", got)
	}
}

// AC-1: `echo "10.0.0.9 pc" >> hosts` after an install into a file without a final
// newline puts the text on the END line.
func TestLineAppendedAfterTheEndMarkerIsKept(t *testing.T) {
	for _, newline := range []string{"\n", "\r\n"} {
		for _, more := range []string{"", "10.0.0.8 tv\n"} {
			original := "# a" + newline + "127.0.0.1 localhost"
			appended := mustAdd(t, original) + joined + more
			if !hostsblock.Complete([]byte(appended)) {
				t.Errorf("%q is not complete", appended)
			}
			want := original + newline + joined + more
			if got := mustRemove(t, appended); got != want {
				t.Errorf("removed = %q\nwant %q", got, want)
			}
			repaired := mustAdd(t, appended)
			wantRepaired := original + newline + strings.ReplaceAll(block, "\n", newline) + joined + more
			if repaired != wantRepaired {
				t.Errorf("repaired = %q\nwant %q", repaired, wantRepaired)
			}
			if got := mustRemove(t, repaired); got != want {
				t.Errorf("removed after the repair = %q\nwant %q", got, want)
			}
		}
	}
}

// AC-4: an incomplete block is not installed, and Add renews it in its place.
func TestAddRepairsAnIncompleteBlock(t *testing.T) {
	tests := []struct{ name, content, want string }{
		{"empty block", user + startLine + endLine + after, user + block + after},
		{"other host", user + startLine + "127.0.0.1 test\n" + endLine + after, user + block + after},
		{"one commented out", user + startLine + "#" + entries + endLine + after, user + block + after},
		{"one other address", user + startLine + strings.Replace(entries, "127.0.0.1", "10.0.0.1", 1) + endLine + after, user + block + after},
		{"one missing", user + startLine + entries[strings.Index(entries, "\n")+1:] + endLine + after, user + block + after},
		{"redirects outside the block", entries + startLine + endLine, entries + block},
		{"redirects after the block", startLine + endLine + entries, block + entries},
		{"text after the END marker", user + startLine + endMarker + joined, user + block + joined},
		{"no final newline stays", user + startLine + endMarker, user + strings.TrimSuffix(block, "\n")},
		{"line ending of the lines before the block", "# x\r\n" + crlf(startLine+endLine) + "# y\n", "# x\r\n" + crlf(block) + "# y\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if hostsblock.Complete([]byte(tt.content)) {
				t.Error("the incomplete block counts as installed")
			}
			if got := mustAdd(t, tt.content); got != tt.want {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

// AC-3: damaged markers are named with their lines, and there is no new text.
func TestDamagedMarkers(t *testing.T) {
	tests := []struct{ name, content, problem string }{
		{"END missing", startLine + entries, "the END marker is missing (START is on line 2)"},
		{"START missing", entries + endLine, "the START marker is missing (END is on line 6)"},
		{"START repeated", startLine + startLine + entries + endLine, "the START marker is repeated (lines 2, 3)"},
		{"END repeated", startLine + entries + endLine + endLine, "the END marker is repeated (lines 7, 8)"},
		{"block repeated", block + block + block, "the START marker is repeated (lines 2, 8, 14)"},
		{"wrong order", endLine + entries + startLine, "the END marker is before the START marker (lines 2 and 7)"},
		{"START edited", "#x" + startLine + entries + endLine, "the START marker was edited (line 2)"},
		{"END edited", startLine + entries + "x" + endLine, "the END marker was edited (line 7)"},
		{"END twice on one line", startLine + entries + endMarker + endLine, "the END marker was edited (line 7)"},
		{"text joined to START", strings.TrimSuffix(startLine, "\n") + joined + entries + endLine, "the START marker was edited (line 2)"},
		{"both edited", strings.ReplaceAll(block, "# NMS", "#NMS"), "the START marker was edited (line 2)"},
		{"no-break space is no white space", "\u00a0" + block, "the START marker was edited (line 2)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			content := []byte(user + tt.content + after)
			for name, change := range map[string]func() ([]byte, error){
				"Add":    func() ([]byte, error) { return hostsblock.Add(content, hostsblock.LF) },
				"Remove": func() ([]byte, error) { return hostsblock.Remove(content) },
			} {
				got, err := change()
				damage, ok := errors.AsType[*hostsblock.MarkerError](err)
				if !ok {
					t.Fatalf("%s: error = %v, want a MarkerError", name, err)
				}
				if damage.Problem != tt.problem {
					t.Errorf("%s: problem = %q\nwant %q", name, damage.Problem, tt.problem)
				}
				if got != nil {
					t.Errorf("%s returned %q with the error", name, got)
				}
			}
			if hostsblock.Complete(content) {
				t.Error("the damaged block counts as installed")
			}
		})
	}
}

// AC-4: white space around a marker and another spelling of the entries are valid.
func TestCompleteAcceptsOtherSpelling(t *testing.T) {
	names := "MERGED-nms-auth.nomanssky.com merged-nms-static.NOMANSSKY.com\v" +
		"merged-nms-discovery.nomanssky.com\fmerged-nms-contentreport.nomanssky.com"
	for _, content := range []string{
		startLine + "\t127.0.0.1\t" + names + " # note\r\n" + endLine,
		" \t" + startLine + entries + "  " + endMarker + " \t\r\n",
		"# \xe9\x81\n" + block,
	} {
		if !hostsblock.Complete([]byte(content)) {
			t.Errorf("%q is not complete", content)
		}
		if got := mustAdd(t, content); got != content {
			t.Errorf("Add changed the complete block to %q", got)
		}
	}
	if hostsblock.Complete([]byte(user)) {
		t.Error("a file without a block counts as installed")
	}
}

// AC-4: the redirects that an uninstall must report, wherever they are.
func TestActiveHosts(t *testing.T) {
	all := []string{
		"merged-nms-auth.nomanssky.com", "merged-nms-contentreport.nomanssky.com",
		"merged-nms-discovery.nomanssky.com", "merged-nms-static.nomanssky.com",
	}
	tests := []struct {
		name, content string
		want          []string
	}{
		{"none", user, nil},
		{"empty", "", nil},
		{"address without a name", "127.0.0.1\n\n", nil},
		{"all, sorted", entries, all},
		{"each only once", entries + block, all},
		{"damaged block", startLine + entries, all},
		{"one without a newline", user + "127.0.0.1 x merged-nms-static.nomanssky.com", all[3:]},
		{"upper case", "127.0.0.1 MERGED-NMS-AUTH.NOMANSSKY.COM\r\n", all[:1]},
		{"comment", "# 127.0.0.1 merged-nms-auth.nomanssky.com\n", nil},
		{"word in a comment", "127.0.0.1 x # merged-nms-auth.nomanssky.com\n", nil},
		{"after a comment sign", "127.0.0.1 x#merged-nms-auth.nomanssky.com\n", nil},
		{"longer name", "127.0.0.1 xmerged-nms-auth.nomanssky.com\n", nil},
		{"other address", "0.0.0.0 merged-nms-auth.nomanssky.com\n", nil},
		{"no-break space is no white space", "127.0.0.1\u00a0merged-nms-auth.nomanssky.com\n", nil},
		{"next line sign is no white space", "127.0.0.1\u0085merged-nms-auth.nomanssky.com\n", nil},
		{"lone CR is no line end", "# x\r127.0.0.1 merged-nms-auth.nomanssky.com\n", nil},
	}
	for _, tt := range tests {
		if got := hostsblock.ActiveHosts([]byte(tt.content)); !slices.Equal(got, tt.want) {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
}

func FuzzAddThenRemove(f *testing.F) {
	for _, seed := range []string{
		"", "\n", user, "# x\r\n# y", "# d\r", block, "# x\n" + strings.TrimSuffix(block, "\n"),
		startLine + endMarker + joined, startLine, endLine + startLine, "\xff\n" + crlf(block) + after,
	} {
		f.Add([]byte(seed), true)
		f.Add([]byte(seed), false)
	}
	f.Fuzz(func(t *testing.T, original []byte, windows bool) {
		newline := hostsblock.LF
		if windows {
			newline = hostsblock.CRLF
		}
		without, removeErr := hostsblock.Remove(original)
		installed, err := hostsblock.Add(original, newline)
		if (err == nil) != (removeErr == nil) {
			t.Fatalf("Add: %v, Remove: %v", err, removeErr)
		}
		if err != nil {
			return
		}
		if !hostsblock.Complete(installed) {
			t.Fatalf("not complete after Add: %q", installed)
		}
		again, err := hostsblock.Add(installed, newline)
		if err != nil || !bytes.Equal(again, installed) {
			t.Fatalf("a second Add gives %q, %v", again, err)
		}
		removed, err := hostsblock.Remove(installed)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(removed, []byte("NMS-EXPEDITIONS-ONLINE")) && !bytes.Contains(without, []byte("NMS-EXPEDITIONS-ONLINE")) {
			t.Fatalf("a marker is left in %q", removed)
		}
		if bytes.Equal(without, original) && !bytes.Equal(removed, original) {
			t.Fatalf("removed = %q, want the original %q", removed, original)
		}
	})
}
