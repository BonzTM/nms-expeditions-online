package hosts

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/BonzTM/nms-expeditions-online/internal/core/hostsblock"
)

// The criteria (AC-n) are in specs/0001-release-1-1-3.md. The text rules have their own
// tests in core/hostsblock. These tests prove what is on the disk.

const (
	startMarker = "# NMS-EXPEDITIONS-ONLINE-START"
	endMarker   = "# NMS-EXPEDITIONS-ONLINE-END"
	startLine   = startMarker + "\n"
	endLine     = endMarker + "\n"
	authEntry   = "127.0.0.1 merged-nms-auth.nomanssky.com\n"
	entries     = authEntry +
		"127.0.0.1 merged-nms-static.nomanssky.com\n" +
		"127.0.0.1 merged-nms-discovery.nomanssky.com\n" +
		"127.0.0.1 merged-nms-contentreport.nomanssky.com\n"
	block  = startLine + entries + endLine
	user   = "127.0.0.1 localhost\n"
	after  = "10.0.0.5 nas\n"
	joined = "10.0.0.9 pc\n"
)

func crlf(text string) string { return strings.ReplaceAll(text, "\n", "\r\n") }

// native is the text with the line ending of the system. It does not use the constant of
// the program, which can be wrong.
func native(text string) string {
	if runtime.GOOS == "windows" {
		return crlf(text)
	}
	return text
}

// newFile makes a hosts file in its own folder. The step after a change does nothing,
// because on Windows it changes the DNS cache of the computer.
func newFile(t *testing.T, content string) *File {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hosts")
	put(t, path, content)
	return fileAt(path)
}

func fileAt(path string) *File {
	file := New(path)
	file.afterChange = func(context.Context, string) error { return nil }
	return file
}

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func contentOf(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func requireText(t *testing.T, file *File, want string) {
	t.Helper()
	if got := contentOf(t, file.path); got != want {
		t.Fatalf("content = %q\nwant %q", got, want)
	}
}

func requireNamesIn(t *testing.T, folder string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(entries))
	for _, entry := range entries {
		got = append(got, entry.Name())
	}
	if !slices.Equal(got, want) {
		t.Fatalf("the folder has %q, want %q", got, want)
	}
}

func requireState(t *testing.T, file *File, want State) {
	t.Helper()
	status, err := file.Status(t.Context())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.State != want {
		t.Fatalf("state = %d, want %d", status.State, want)
	}
}

type action struct {
	name string
	run  func(*File, context.Context) (Result, error)
	// before is a file that the action must change.
	before string
}

func actions() []action {
	return []action{{"install", (*File).Install, user}, {"uninstall", (*File).Uninstall, user + block}}
}

func must(t *testing.T, run func(*File, context.Context) (Result, error), file *File) Result {
	t.Helper()
	result, err := run(file, t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if result.Warning != nil {
		t.Fatalf("warning: %v", result.Warning)
	}
	return result
}

// mustChange is for a test of what survives a change. Without one, it proves nothing.
func mustChange(t *testing.T, run func(*File, context.Context) (Result, error), file *File) {
	t.Helper()
	before := contentOf(t, file.path)
	if !must(t, run, file).Changed || contentOf(t, file.path) == before {
		t.Fatal("nothing changed")
	}
}

// requireProblem checks the type and returns the text for the player.
func requireProblem(t *testing.T, err error, want Problem) string {
	t.Helper()
	failure, ok := errors.AsType[*Error](err)
	if !ok {
		t.Fatalf("error = %v, want an *Error", err)
	}
	if failure.Problem != want {
		t.Fatalf("problem = %d (%v), want %d", failure.Problem, err, want)
	}
	return failure.Message()
}

func TestAC1InstallThenUninstallRestoresEveryByte(t *testing.T) {
	unterminated := strings.TrimSuffix(block, "\n")
	tests := []struct{ name, original, installed string }{
		{"LF", user, user + block},
		{"CRLF", "# x\r\n", "# x\r\n" + crlf(block)},
		{"two CRLF lines", crlf(user + "::1 localhost\n"), crlf(user + "::1 localhost\n" + block)},
		{"CRLF without a final newline", "# x\r\n# y", "# x\r\n# y\r\n" + crlf(unterminated)},
		{"LF without a final newline", "# x\n# y", "# x\n# y\n" + unterminated},
		{"one line without a newline", "127.0.0.1 localhost", native(user + unterminated)},
		{"not UTF-8", "# caf\xe9 \xff\x81\n" + user, "# caf\xe9 \xff\x81\n" + user + block},
		{"byte order mark", "\xef\xbb\xbf# bom\r\n", "\xef\xbb\xbf# bom\r\n" + crlf(block)},
		{"blank lines at the end", user + "\n\n\n", user + "\n\n\n" + block},
		{"empty", "", native(block)},
		{"one newline", "\n", "\n" + block},
		{"mixed line endings", "# a\r\n# b\n# c\r\n# d\r", "# a\r\n# b\n# c\r\n# d\r\r\n" + crlf(unterminated)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := newFile(t, tt.original)
			requireState(t, file, StateAbsent)
			if !must(t, (*File).Install, file).Changed {
				t.Error("the install reports no change")
			}
			requireText(t, file, tt.installed)
			requireState(t, file, StateInstalled)
			if must(t, (*File).Install, file).Changed {
				t.Error("a second install reports a change")
			}
			requireText(t, file, tt.installed)
			if !must(t, (*File).Uninstall, file).Changed {
				t.Error("the uninstall reports no change")
			}
			requireText(t, file, tt.original)
			requireState(t, file, StateAbsent)
			if must(t, (*File).Uninstall, file).Changed {
				t.Error("a second uninstall reports a change")
			}
			requireText(t, file, tt.original)
			requireNamesIn(t, filepath.Dir(file.path), "hosts")
		})
	}
}

func TestAC1UninstallKeepsLinesAfterTheBlock(t *testing.T) {
	for _, rest := range []string{after, "\n\n# end\n\n", "10.0.0.5 nas", strings.Repeat(after, 99)} {
		file := newFile(t, user+block+rest)
		must(t, (*File).Uninstall, file)
		requireText(t, file, user+rest)
	}
}

// `echo "10.0.0.9 pc" >> hosts` puts the text on the END line of a file without a final
// newline.
func TestAC1LineAppendedAfterTheEndMarkerIsKept(t *testing.T) {
	for _, newline := range []string{"\n", "\r\n"} {
		for _, more := range []string{"", "10.0.0.8 tv\n"} {
			for _, reinstall := range []bool{false, true} {
				original := "# a" + newline + "127.0.0.1 localhost"
				file := newFile(t, original)
				must(t, (*File).Install, file)
				put(t, file.path, contentOf(t, file.path)+joined+more)
				requireState(t, file, StateInstalled)
				if reinstall {
					must(t, (*File).Install, file)
					requireText(t, file, original+newline+strings.ReplaceAll(block, "\n", newline)+joined+more)
				}
				must(t, (*File).Uninstall, file)
				requireText(t, file, original+newline+joined+more)
			}
		}
	}
}

func TestAC1RepairKeepsTheLineAfterTheEndMarker(t *testing.T) {
	file := newFile(t, user+startLine+endMarker+joined)
	requireState(t, file, StateAbsent)
	must(t, (*File).Install, file)
	requireText(t, file, user+block+joined)
}

func TestAC3DamagedMarkersChangeNothingAndAreNamed(t *testing.T) {
	tests := []struct{ name, content, problem string }{
		{"END missing", startLine + entries, "END marker is missing"},
		{"START missing", entries + endLine, "START marker is missing"},
		{"START repeated", startLine + block, "START marker is repeated"},
		{"END repeated", block + endLine, "END marker is repeated"},
		{"block repeated", block + block, "START marker is repeated"},
		{"wrong order", endLine + entries + startLine, "END marker is before the START marker"},
		{"START edited", "#x" + block, "START marker was edited"},
		{"END edited", startLine + entries + "x" + endLine, "END marker was edited"},
		{"END twice on a line", startLine + entries + endMarker + endLine, "END marker was edited"},
		{"text joined to START", startMarker + joined + entries + endLine, "START marker was edited"},
		{"both edited", strings.ReplaceAll(block, "# NMS", "#NMS"), "START marker was edited"},
	}
	for _, tt := range tests {
		for _, action := range actions() {
			t.Run(tt.name+"/"+action.name, func(t *testing.T) {
				content := user + tt.content + after
				file := newFile(t, content)
				before := infoOf(t, file.path)
				result, err := action.run(file, t.Context())
				message := requireProblem(t, err, ProblemDamaged)
				if result.Changed {
					t.Error("the result reports a change")
				}
				if _, ok := errors.AsType[*hostsblock.MarkerError](err); !ok {
					t.Error("the MarkerError is lost")
				}
				for _, text := range []string{tt.problem, "Keep everything else"} {
					if !strings.Contains(message, text) {
						t.Errorf("%q is not in: %s", text, message)
					}
				}
				requireText(t, file, content)
				now := infoOf(t, file.path)
				if !os.SameFile(before, now) || !before.ModTime().Equal(now.ModTime()) {
					t.Error("the file was written")
				}
				requireState(t, file, StateDamaged)
			})
		}
	}
}

func infoOf(t *testing.T, path string) fs.FileInfo {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func TestAC4IncompleteBlockIsNotInstalledAndInstallRepairsIt(t *testing.T) {
	tests := []struct {
		name, inside string
		state        State
	}{
		{"empty block", "", StateAbsent},
		{"other host", "127.0.0.1 test\n", StateAbsent},
		{"one commented out", "#" + entries, StateLeftover},
		{"one other address", strings.Replace(entries, "127.0.0.1", "10.0.0.1", 1), StateLeftover},
		{"one missing", strings.TrimPrefix(entries, authEntry), StateLeftover},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := newFile(t, user+startLine+tt.inside+endLine+after)
			requireState(t, file, tt.state)
			must(t, (*File).Install, file)
			requireState(t, file, StateInstalled)
			requireText(t, file, user+block+after)
		})
	}
}

func TestAC4Status(t *testing.T) {
	auth := []string{"merged-nms-auth.nomanssky.com"}
	all := []string{
		"merged-nms-auth.nomanssky.com", "merged-nms-contentreport.nomanssky.com",
		"merged-nms-discovery.nomanssky.com", "merged-nms-static.nomanssky.com",
	}
	spelled := "\t127.0.0.1\t" + strings.ToUpper(strings.Join(all, " ")) + " # note\n"
	tests := []struct {
		name, content string
		state         State
		redirects     []string
	}{
		{"none", user, StateAbsent, nil},
		{"one", user + authEntry, StateLeftover, auth},
		{"all without a block", entries, StateLeftover, all},
		{"all outside an empty block", entries + startLine + endLine, StateLeftover, all},
		{"installed", user + block, StateInstalled, all},
		{"installed, not UTF-8", "# \xe9\x81\n" + block, StateInstalled, all},
		{"installed, other spelling", startLine + spelled + endLine, StateInstalled, all},
		{"damaged with redirects", startLine + entries, StateDamaged, all},
		{"damaged without redirects", startLine, StateDamaged, nil},
		{"comment", "# " + authEntry, StateAbsent, nil},
		{"other name", "127.0.0.1 xmerged-nms-auth.nomanssky.com\n", StateAbsent, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, err := newFile(t, tt.content).Status(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if status.State != tt.state || !slices.Equal(status.Redirects, tt.redirects) {
				t.Errorf("status = %+v, want %d %q", status, tt.state, tt.redirects)
			}
		})
	}
}

func TestAC4UninstallReportsRedirectsThatRemain(t *testing.T) {
	for name, content := range map[string]string{"no markers": entries, "block and a copy": entries + block} {
		t.Run(name, func(t *testing.T) {
			file := newFile(t, content)
			result, err := file.Uninstall(t.Context())
			message := requireProblem(t, err, ProblemLeftover)
			failure, ok := errors.AsType[*Error](err)
			if !ok || len(failure.Hosts) != 4 || !strings.Contains(message, "merged-nms-auth.nomanssky.com") {
				t.Errorf("error = %#v, message: %s", failure, message)
			}
			if result.Changed != (content != entries) {
				t.Errorf("Changed = %t", result.Changed)
			}
			requireText(t, file, entries)
		})
	}
}

// A redirect can share its line with a name of the user, so the advice is about names.
func TestAC4LeftoverAdviceKeepsTheOtherNamesOfTheLine(t *testing.T) {
	content := "127.0.0.1 localhost merged-nms-auth.nomanssky.com\n"
	file := newFile(t, content)
	_, err := file.Uninstall(t.Context())
	message := requireProblem(t, err, ProblemLeftover)
	for _, text := range []string{"remove only these names", "Keep everything else, also on the same lines"} {
		if !strings.Contains(message, text) {
			t.Errorf("%q is not in: %s", text, message)
		}
	}
	requireText(t, file, content)
}

func TestAC4UninstallReadsTheFileAgain(t *testing.T) {
	file := newFile(t, user+block)
	// Another program puts the entries back as soon as the block is gone.
	file.afterChange = func(context.Context, string) error {
		put(t, file.path, user+entries)
		return nil
	}
	_, err := file.Uninstall(t.Context())
	requireProblem(t, err, ProblemLeftover)
}

func TestAC5MissingFileIsNotCreated(t *testing.T) {
	folder := t.TempDir()
	file := fileAt(filepath.Join(folder, "hosts"))
	for _, action := range actions() {
		_, err := action.run(file, t.Context())
		requireProblem(t, err, ProblemMissing)
	}
	status, err := file.Status(t.Context())
	requireProblem(t, err, ProblemMissing)
	if status.State != StateUnknown {
		t.Errorf("state = %d", status.State)
	}
	requireNamesIn(t, folder)
}

func TestAFolderIsRefused(t *testing.T) {
	file := fileAt(t.TempDir())
	for _, action := range actions() {
		_, err := action.run(file, t.Context())
		requireProblem(t, err, ProblemNotAFile)
	}
}

func TestSizeLimit(t *testing.T) {
	grow := func(t *testing.T, file *File, size int64) {
		t.Helper()
		if err := os.Truncate(file.path, size); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("over the limit", func(t *testing.T) {
		file := newFile(t, user)
		grow(t, file, maxBytes+1)
		_, err := file.Status(t.Context())
		requireProblem(t, err, ProblemTooLarge)
		_, err = file.Install(t.Context())
		requireProblem(t, err, ProblemTooLarge)
	})
	t.Run("the block does not fit", func(t *testing.T) {
		file := newFile(t, user)
		grow(t, file, maxBytes)
		requireState(t, file, StateAbsent)
		_, err := file.Install(t.Context())
		requireProblem(t, err, ProblemTooLarge)
		if size := infoOf(t, file.path).Size(); size != maxBytes {
			t.Errorf("size = %d", size)
		}
	})
}

func TestCanceledContextChangesNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, action := range actions() {
		file := newFile(t, action.before)
		if _, err := action.run(file, ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: error = %v", action.name, err)
		}
		requireText(t, file, action.before)
	}
}

// The file is correct then, so the call is a success with a warning.
func TestFailedLastStepIsAWarning(t *testing.T) {
	failed := errors.New("the cache is stuck")
	for _, action := range actions() {
		ctx, cancel := context.WithCancel(t.Context())
		file := newFile(t, action.before)
		write := file.write
		file.write = func(ctx context.Context, path string, original, content []byte) error {
			defer cancel() // Ctrl+C during the write must not skip the last step
			return write(ctx, path, original, content)
		}
		file.afterChange = func(ctx context.Context, _ string) error { return errors.Join(failed, ctx.Err()) }
		result, err := file.change(ctx, func([]byte) ([]byte, error) { return []byte(after), nil })
		if err != nil || !result.Changed || !errors.Is(result.Warning, failed) || errors.Is(result.Warning, context.Canceled) {
			t.Errorf("%s: %+v, %v", action.name, result, err)
		}
		requireText(t, file, after)
	}
}

func TestFileOfAnotherProgramIsNotOverwritten(t *testing.T) {
	for _, action := range actions() {
		file := newFile(t, action.before)
		write := file.write
		file.write = func(ctx context.Context, path string, original, content []byte) error {
			put(t, path, action.before+after)
			return write(ctx, path, original, content)
		}
		_, err := action.run(file, t.Context())
		requireProblem(t, err, ProblemChanged)
		requireText(t, file, action.before+after)
		requireNamesIn(t, filepath.Dir(file.path), "hosts")
	}
}

// AC-5: each problem has its own text, and none tells the player to delete own entries.
func TestMessages(t *testing.T) {
	seen := map[string]Problem{}
	for problem := ProblemOther; problem <= ProblemLeftover; problem++ {
		failure := &Error{Problem: problem, Path: "/x/hosts", Hosts: []string{"a.example"}, Err: errors.New("cause")}
		message := failure.Message()
		if other, found := seen[message]; found {
			t.Errorf("problems %d and %d have the same message", problem, other)
		}
		seen[message] = problem
		if len(message) > 400 || !strings.Contains(message, "/x/hosts") || !strings.HasSuffix(message, ".") {
			t.Errorf("problem %d: %s", problem, message)
		}
		if strings.Contains(message, "remove only") && !strings.Contains(message, "Keep everything else") {
			t.Errorf("problem %d does not protect the entries of the user: %s", problem, message)
		}
		if strings.Contains(strings.ToLower(message), "delete") {
			t.Errorf("problem %d: %s", problem, message)
		}
	}
}

// memoryFile fails when its budget of written bytes is used up.
type memoryFile struct {
	content []byte
	budgets []int // one for each WriteAt; no entry means no limit
	synced  []byte
	fail    error // of Truncate and Sync
}

var errDiskFull = errors.New("no space left")

func (m *memoryFile) ReadAt(p []byte, offset int64) (int, error) {
	return bytes.NewReader(m.content).ReadAt(p, offset)
}

func (m *memoryFile) WriteAt(p []byte, offset int64) (int, error) {
	n := len(p)
	if len(m.budgets) > 0 {
		n = min(n, m.budgets[0])
		m.budgets = m.budgets[1:]
	}
	end := int(offset) + n
	if end > len(m.content) {
		m.content = append(m.content, make([]byte, end-len(m.content))...)
	}
	copy(m.content[offset:], p[:n])
	if n < len(p) {
		return n, errDiskFull
	}
	return n, nil
}

func (m *memoryFile) Truncate(size int64) error {
	if m.fail == nil {
		m.content = m.content[:size]
	}
	return m.fail
}

func (m *memoryFile) Sync() error {
	m.synced = bytes.Clone(m.content)
	return m.fail
}

func TestAC5FailedRewriteRestoresTheOriginal(t *testing.T) {
	original, content := []byte(startLine+endLine+strings.Repeat(after, 30)), []byte(block+strings.Repeat(after, 30))
	for budget := range len(content) - len(startLine) {
		file := &memoryFile{content: bytes.Clone(original), budgets: []int{budget}}
		err := rewrite(file, original, content)
		if !errors.Is(err, errDiskFull) || errors.Is(err, errNotRestored) {
			t.Fatalf("after %d bytes: error = %v", budget, err)
		}
		if !bytes.Equal(file.content, original) || !bytes.Equal(file.synced, original) {
			t.Fatalf("after %d bytes: content = %q", budget, file.content)
		}
	}
}

func TestAC5FailedRestoreIsReported(t *testing.T) {
	original, content := []byte(startLine+endLine+strings.Repeat(after, 30)), []byte(block+strings.Repeat(after, 30))
	file := &memoryFile{content: bytes.Clone(original), budgets: []int{100, 5}}
	err := rewrite(file, original, content)
	if !errors.Is(err, errNotRestored) || !errors.Is(err, errDiskFull) || problemOf(err) != ProblemNotRestored {
		t.Errorf("error = %v", err)
	}
	if bytes.Equal(file.content, original) {
		t.Error("the fake did not damage the file, so this test proves nothing")
	}
}

func TestAC5RefusedWritesAreNoDamage(t *testing.T) {
	file := &memoryFile{content: []byte(user), budgets: []int{0, 0}, fail: errDiskFull}
	if err := rewrite(file, []byte(user), []byte(user+block)); errors.Is(err, errNotRestored) || !errors.Is(err, errDiskFull) {
		t.Errorf("error = %v", err)
	}
}

func TestAC1RewriteSyncsTheNewContent(t *testing.T) {
	file := &memoryFile{content: []byte(user)}
	if err := rewrite(file, []byte(user), []byte(user+block)); err != nil || string(file.synced) != user+block {
		t.Errorf("synced = %q, %v", file.synced, err)
	}
}

// A crash can stop the write after each byte. An install then leaves all old lines in
// front, and an uninstall leaves each byte after the block somewhere behind it.
func TestInterruptedRewriteLosesNoByteOfTheUser(t *testing.T) {
	var tail strings.Builder
	for i := range 400 {
		tail.WriteString(string(rune('Ā' + i))) // each one is unique
	}
	for _, rest := range []string{"", after, tail.String()} {
		installed := user + rest + block
		for budget := range len(block) {
			file := &memoryFile{content: []byte(user + rest), budgets: []int{budget, 0}, fail: errDiskFull}
			if err := rewrite(file, []byte(user+rest), []byte(installed)); !errors.Is(err, errDiskFull) {
				t.Fatal(err)
			}
			if !strings.HasPrefix(string(file.content), user+rest) {
				t.Fatalf("install stopped after %d bytes: %q", budget, file.content)
			}
		}
		original := user + block + rest
		for budget := range len(rest) + 1 {
			file := &memoryFile{content: []byte(original), budgets: []int{budget, 0}, fail: errDiskFull}
			if err := rewrite(file, []byte(original), []byte(user+rest)); !errors.Is(err, errDiskFull) {
				t.Fatal(err)
			}
			left, found := strings.CutPrefix(string(file.content), user)
			// The first bytes moved to the front. The others are still at the end.
			start := commonPrefix([]byte(original), []byte(user+rest)) - len(user)
			moved := min(start+budget, len(rest))
			if !found || !strings.HasPrefix(left, rest[:moved]) || !strings.HasSuffix(left[moved:], rest[moved:]) {
				t.Fatalf("uninstall stopped after %d bytes: %q", budget, file.content)
			}
		}
	}
}
