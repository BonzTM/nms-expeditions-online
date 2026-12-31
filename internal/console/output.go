package console

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	// maxWaiting is how much text waits for a blocked console before lines of the proxy
	// are dropped.
	maxWaiting = 64 << 10
	// maxLine limits one line from a file or the network.
	maxLine = 300
	// finishLimit is how long the end of the program waits for the console.
	finishLimit = time.Second
)

// Output writes the text of the program in its order. No call waits for the console: a
// selection in a Windows console blocks every write until the player ends it, and the proxy
// must answer the game and remove its certificate meanwhile. So a goroutine writes, and it
// exists only while text waits. Several goroutines can use an Output at the same time.
type Output struct {
	console io.Writer

	mu      sync.Mutex // guards the fields below, and nobody writes while holding it
	waiting []byte
	dropped int
	writes  bool
	written chan struct{} // closed when no text waits
}

// NewOutput returns an Output for this console.
func NewOutput(console io.Writer) *Output {
	written := make(chan struct{})
	close(written)
	return &Output{console: console, written: written}
}

// Log writes one line of the proxy. The line can have text from the network. While the
// console is blocked and much text waits, it only counts the line.
func (o *Output) Log(line string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.waiting) > maxWaiting {
		o.dropped++
		return
	}
	o.add("  " + oneLine(line) + "\n")
}

// say writes text of the menu and a line end. It is never dropped. ask waits for the
// console, so not more than the text between two questions can wait.
func (o *Output) say(text string) { o.print(text + "\n") }

func (o *Output) print(text string) { o.printRaw(strings.Map(printable, text)) }

// printRaw is only for text of the program itself.
func (o *Output) printRaw(text string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.add(text)
}

// add needs the lock.
func (o *Output) add(text string) {
	o.countDropped()
	o.waiting = append(o.waiting, text...)
	if !o.writes {
		o.writes, o.written = true, make(chan struct{})
		go o.write()
	}
}

// countDropped says at the right place how many lines are missing. It needs the lock.
func (o *Output) countDropped() {
	if o.dropped > 0 {
		o.waiting = fmt.Appendf(o.waiting, "  ... and %d more lines\n", o.dropped)
		o.dropped = 0
	}
}

// write ignores a failure: a closed terminal makes every write fail, and the cleanup must
// continue.
func (o *Output) write() {
	for text := o.take(); text != nil; text = o.take() {
		_, _ = o.console.Write(text) //nolint:errcheck // see above
	}
}

// take returns the text that waits, or nil when the goroutine has nothing more to do.
func (o *Output) take() []byte {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.countDropped()
	text := o.waiting
	o.waiting = nil
	if len(text) == 0 {
		o.writes = false
		close(o.written)
		return nil
	}
	return text
}

// whenWritten returns a channel that closes when no text waits.
func (o *Output) whenWritten() <-chan struct{} {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.written
}

// finish waits for the last text, but not for a blocked console.
func (o *Output) finish() {
	select {
	case <-o.whenWritten():
	case <-time.After(finishLimit):
	}
}

// printable keeps control characters of a file name or a server away from the console.
func printable(char rune) rune {
	if char == '\n' || unicode.IsPrint(char) {
		return char
	}
	return '?'
}

// oneLine makes one printable line of limited length from foreign text.
func oneLine(text string) string {
	text = strings.ReplaceAll(strings.Map(printable, text), "\n", "?")
	count := 0
	for index := range text {
		if count == maxLine {
			return text[:index] + "..."
		}
		count++
	}
	return text
}
