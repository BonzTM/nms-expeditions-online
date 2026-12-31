package console

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
)

const maxRefused = 5

// file is a usable expedition file.
type file struct {
	path       string
	expedition core.Expedition
}

func (f file) String() string {
	return fmt.Sprintf("%s (SeasonId=%s)", nameOf(f.path), oneLine(f.expedition.SeasonID.String()))
}

type refusal struct {
	path   string
	reason error
}

// scan has every file that was found.
type scan struct {
	valid   []file
	refused []refusal
}

// nameOf keeps a file name in its line.
func nameOf(path string) string { return oneLine(filepath.Base(path)) }

// picker finds the expedition file. With several files it asks once and keeps the answer
// for the session.
type picker struct {
	folder, argument string
	prompts          *prompts
	answer           string
}

// scan reads the files again, because the player can add one while the menu is open.
func (p *picker) scan() scan {
	paths := []string{p.argument}
	if p.argument == "" {
		paths = jsonFiles(p.folder)
	}
	var found scan
	for _, path := range paths {
		expedition, err := loadExpedition(path)
		if err != nil {
			found.refused = append(found.refused, refusal{path, err})
			continue
		}
		found.valid = append(found.valid, file{path, expedition})
	}
	return found
}

// pick returns nil when there is no usable file or the player gave no answer.
func (p *picker) pick(found scan) *file {
	if len(found.valid) == 1 {
		return &found.valid[0]
	}
	index := slices.IndexFunc(found.valid, func(f file) bool { return f.path == p.answer })
	if index < 0 && len(found.valid) > 0 {
		index = p.ask(found.valid)
	}
	if index < 0 {
		return nil
	}
	p.answer = found.valid[index].path
	return &found.valid[index]
}

// ask returns the index of the file, or -1 without an answer.
func (p *picker) ask(choices []file) int {
	out := p.prompts.out
	out.say("Several expedition files found:")
	for i, choice := range choices {
		out.say(fmt.Sprintf("  %d. %s", i+1, choice))
	}
	for { // each round reads one answer, and the end of the input ends the loop
		answer, why := p.prompts.ask(fmt.Sprintf("\nSelect expedition file (1-%d): ", len(choices)))
		if why != answered {
			return -1
		}
		number, err := strconv.ParseUint(answer, 10, 31)
		if err == nil && number >= 1 && number <= uint64(len(choices)) {
			return int(number) - 1
		}
		out.say("Type one of the numbers.")
	}
}

// jsonFiles returns the JSON files of a folder in the order of their names. A folder that
// cannot be read has none.
func jsonFiles(folder string) []string {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil
	}
	var paths []string
	for _, entry := range entries {
		path := filepath.Join(folder, entry.Name())
		if isJSONName(entry.Name()) && !isFolder(path) {
			paths = append(paths, path)
		}
	}
	return paths
}

func isJSONName(name string) bool {
	return strings.EqualFold(filepath.Ext(name), ".json") && len(name) > len(".json")
}

// isFolder follows a link. A broken link is a file that cannot be read.
func isFolder(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

var (
	errNoFile   = errors.New("the file does not exist")
	errNotAFile = errors.New("not a file")
)

// loadExpedition returns an error that is the reason for the player.
func loadExpedition(path string) (core.Expedition, error) {
	data, err := readFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return core.Expedition{}, errNoFile
	}
	if failure, ok := errors.AsType[*fs.PathError](err); ok {
		return core.Expedition{}, fmt.Errorf("cannot read it: %w", failure.Err)
	}
	if err != nil {
		return core.Expedition{}, err
	}
	return core.ParseExpedition(data)
}

// readFile reads at most one byte more than an expedition can have. It refuses a pipe
// before it opens it, because the open would wait.
func readFile(path string) (data []byte, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errNotAFile
	}
	source, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, source.Close()) }()
	return io.ReadAll(io.LimitReader(source, core.MaxExpeditionSize+1))
}
