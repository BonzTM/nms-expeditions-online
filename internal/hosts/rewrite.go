package hosts

import (
	"bytes"
	"fmt"
	"io"
)

// openFile is what rewrite needs of an *os.File.
type openFile interface {
	io.ReaderAt
	io.WriterAt
	Truncate(size int64) error
	Sync() error
}

// rewrite changes an existing file in place. Nobody else can write it meanwhile on
// Windows. If it fails, the original content is back, or the error is errNotRestored.
//
// It writes only from the first byte that differs. An added block goes to the end, so an
// interruption leaves the old lines untouched. A removal moves the lines after the block
// to the front and cuts the end last, so each of their bytes is in the file at any moment.
// A line that is longer than the removed block can be in two parts then.
func rewrite(file openFile, original, content []byte) error {
	if err := requireContent(file, original); err != nil {
		return err
	}
	start := commonPrefix(original, content)
	err := overwrite(file, start, content)
	if err == nil {
		return nil
	}
	if overwrite(file, start, original) == nil || requireContent(file, original) == nil {
		return err // the second case: the disk refused both writes completely
	}
	return fmt.Errorf("%w: %w", errNotRestored, err)
}

// requireContent gives errChanged if the file does not have this content.
func requireContent(file io.ReaderAt, want []byte) error {
	current, err := readAll(file)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, want) {
		return errChanged
	}
	return nil
}

// overwrite has the moved lines on the disk before it cuts the end. Otherwise, the disk
// could cut first.
func overwrite(file openFile, start int, content []byte) error {
	if _, err := file.WriteAt(content[start:], int64(start)); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Truncate(int64(len(content))); err != nil {
		return err
	}
	return file.Sync()
}

func commonPrefix(a, b []byte) int {
	n := min(len(a), len(b))
	for i := range n {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}
