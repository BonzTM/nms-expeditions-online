package console_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
)

// AC-6: every *.json without case, and nothing else.
func TestFileNames(t *testing.T) {
	for name, found := range map[string]bool{
		"SEASON_DATA_CACHE_S22.JSON": true, "SEASON_DATA_CACHE (1).JSON": true, "x.json": true, ".a.Json": true,
		"x.json.txt": false, "xjson": false, ".json": false,
	} {
		synctest.Test(t, func(t *testing.T) {
			p := launch(t, setup{files: map[string]string{name: `{"SeasonId": 22}`}})
			if got := strings.Contains(p.output(), "  Expedition:  "+name+" (SeasonId=22)\n"); got != found {
				t.Errorf("%s found = %v", name, got)
			}
			if !found && !strings.Contains(p.output(), "  Expedition:  No usable JSON file found\n") {
				t.Errorf("output = %q", p.output())
			}
		})
	}
}

// AC-6: one question in a session, and the answer stays while the file is there.
func TestSeveralFiles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := launch(t, setup{installed: true, files: map[string]string{
			"b.json": `{"SeasonId": 2}`, "a.json": `{"SeasonId": 1}`, "notes.json": `{}`,
		}})
		p.expect("Several expedition files found:\n  1. a.json (SeasonId=1)\n  2. b.json (SeasonId=2)\n\nSelect expedition file (1-2): ")
		for _, wrong := range []string{"x", "0", "3", "+1", "-1", "", "99999999999999999999999"} {
			p.enter(wrong)
			p.expect("Type one of the numbers.\n\nSelect expedition file (1-2): ")
		}
		p.enter(" 2 ")
		for range 2 {
			p.expect("Expedition:  b.json (SeasonId=2)")
			p.enter("2")
			p.expect("Proxy is running!")
			p.enter("")
			p.enter("")
		}
		if p.proxy.expedition != "2" {
			t.Errorf("season = %s", p.proxy.expedition)
		}
		if got := strings.Count(p.output(), "Several expedition files found"); got != 1 {
			t.Errorf("%d questions", got)
		}
		p.addFiles(map[string]string{"c.json": `{"SeasonId": 3}`})
		if err := os.Remove(filepath.Join(p.folder, "b.json")); err != nil {
			t.Fatal(err)
		}
		p.enter("9")
		p.expect("Several expedition files found:")
	})
}

func TestNoFileSelected(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := launch(t, setup{files: map[string]string{"a.json": `{"SeasonId": 1}`, "b.json": `{"SeasonId": 2}`}})
		p.interrupt <- os.Interrupt
		p.expect("  Expedition:  No file selected\n", "Choice: ")
		p.enter("1")
		p.expect("Select expedition file")
		p.interrupt <- os.Interrupt
		p.expect("(1-2): \n" + pause)
		if strings.Contains(p.output(), "No usable expedition") {
			t.Errorf("output = %q", p.output())
		}
	})
}

// AC-6: the argument needs no .json, and the files of the folder do not count.
func TestArgument(t *testing.T) {
	other := filepath.Join(t.TempDir(), "other place.txt")
	if err := os.WriteFile(other, []byte("\xef\xbb\xbf{\"SeasonId\": 31}"), 0o600); err != nil {
		t.Fatal(err)
	}
	for argument, want := range map[string]string{
		other:                 "Expedition:  other place.txt (SeasonId=31)\n",
		filepath.Dir(other):   ": not a file\n",
		other + "-not-there":  "Not used:    other place.txt-not-there: the file does not exist\n",
		other + "/a.json":     "Not used:    a.json: ",
		"bad\x1b[2J\nname.js": "Not used:    bad?[2J?name.js: ",
	} {
		synctest.Test(t, func(t *testing.T) {
			p := launch(t, setup{files: oneFile, argument: argument})
			p.expect(want)
			if strings.Contains(p.output(), "a.JSON") {
				t.Error("the file of the folder is used")
			}
		})
	}
}

// AC-6: the program does not change its directory, so a relative argument works.
func TestRelativeArgument(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("mine.json", []byte(`{"SeasonId": 5}`), 0o600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		launch(t, setup{argument: "mine.json"}).expect("mine.json (SeasonId=5)")
	})
}

// AC-7: each refused file has its reason.
func TestRefusedFiles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		files := map[string]string{
			"a.JSON": `{"SeasonId": 7}`, "bad.json": "<html>", "large.json": strings.Repeat(" ", 10<<20+1),
			"package.json": "{}", "text.json": `{"SeasonId": "7"}`,
		}
		p := launch(t, setup{files: files})
		p.expect("Not used:    bad.json: it is not JSON", "Not used:    large.json: it is larger than 10 MiB\n",
			"Not used:    package.json: it has no integer SeasonId\n", "Not used:    text.json: it has no integer SeasonId\n",
			"Expedition:  a.JSON (SeasonId=7)")
	})
}

func TestAtMostFiveRefusedFiles(t *testing.T) {
	for count, rest := range map[int]string{5: "  Expedition:  ", 8: "  ... and 3 more\n  Expedition:  "} {
		synctest.Test(t, func(t *testing.T) {
			files := map[string]string{}
			for i := range count {
				files[fmt.Sprintf("bad%d.json", i)] = "{}"
			}
			p := launch(t, setup{files: files})
			p.expect("bad4.json: it has no integer SeasonId\n" + rest)
			if got := strings.Count(p.output(), "Not used:"); got != 5 {
				t.Errorf("%d lines", got)
			}
		})
	}
}

// AC-7: without a usable file nothing starts, and the player gets the next step.
func TestNoUsableFile(t *testing.T) {
	for _, choice := range []string{"1", "2"} {
		synctest.Test(t, func(t *testing.T) {
			p := launch(t, setup{files: map[string]string{"a.json": "{}"}, installed: true})
			p.enter(choice)
			p.expect("No usable expedition JSON file found!\n\n  Not used:    a.json: it has no integer SeasonId\n"+
				"Download your expedition from:\n  https://cwmonkey.github.io/nms-expeditions/\n\n"+
				"Place the downloaded JSON file in:\n  "+p.folder+"\n\n", pause)
			if len(p.proxy.calls) != 0 || p.hosts.installs != 0 {
				t.Errorf("calls = %q, installs = %d", p.proxy.calls, p.hosts.installs)
			}
		})
	}
}

// A folder is not an expedition file, so it is no refused file either.
func TestFolderWithTheNameOfAFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := launch(t, setup{files: oneFile})
		if err := os.Mkdir(filepath.Join(p.folder, "folder.json"), 0o700); err != nil {
			t.Fatal(err)
		}
		p.enter("9")
		p.enter("9")
		if strings.Contains(p.output(), "folder.json") {
			t.Errorf("output = %q", p.output())
		}
	})
}

func TestLongSeasonID(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := launch(t, setup{installed: true, files: map[string]string{"a.json": `{"SeasonId": ` + strings.Repeat("7", 4300) + "}"}})
		short := strings.Repeat("7", 300) + "..."
		p.expect("Expedition:  a.json (SeasonId=" + short + ")\n")
		p.enter("2")
		p.expect("Loaded expedition: SeasonId=" + short + "\n")
	})
}
