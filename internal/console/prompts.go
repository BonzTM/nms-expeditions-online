package console

import (
	"bufio"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

// lateSignalLimit is how long the program waits for the signal of a closed terminal.
const lateSignalLimit = 500 * time.Millisecond

// Signals are the requests to stop. Each channel needs a buffer of one: the menu reads it
// only while it waits, so a request during a cleanup stays there and interrupts nothing.
type Signals struct {
	// Interrupt is Ctrl+C. It ends a question or the proxy, and not the program.
	Interrupt <-chan os.Signal
	// Terminate ends the program after the cleanup.
	Terminate <-chan os.Signal
}

// ending says why a wait is over.
type ending int

const (
	answered ending = iota
	inputEnded
	interrupted
	terminated
)

// prompts asks the player. Only the goroutine of the menu uses it.
type prompts struct {
	input      *input
	out        *Output
	signals    Signals
	terminated os.Signal // nil until the first request to end
	inputEnded bool      // also when a later read worked
}

// ask returns the answer without outer spaces. Without an answer the question changes
// nothing. After a request to end it asks nothing.
func (p *prompts) ask(question string) (string, ending) {
	if p.isTerminated() {
		return "", terminated
	}
	p.out.print(question)
	if _, why := await(p, p.out.whenWritten()); why != answered {
		return "", p.withoutAnswer(why)
	}
	text, why := p.readLine()
	if why != answered {
		return "", p.withoutAnswer(why)
	}
	return strings.TrimSpace(text), answered
}

// withoutAnswer ends the line of the question.
func (p *prompts) withoutAnswer(why ending) ending {
	if why != terminated {
		p.out.say("")
	}
	return why
}

func (p *prompts) pause() { p.ask("Press Enter to return to menu...") }

func (p *prompts) readLine() (string, ending) {
	line, why := await(p, p.input.next())
	if why != answered {
		return "", why
	}
	p.input.reading = nil
	if line.err != nil {
		p.inputEnded = true
		return "", inputEnded
	}
	return line.text, answered
}

// isTerminated also finds a request that came while the program did something else.
func (p *prompts) isTerminated() bool {
	if p.terminated == nil {
		select {
		case p.terminated = <-p.signals.Terminate:
		default:
		}
	}
	return p.terminated != nil
}

// awaitLateSignal is for the end of the program. A closed terminal ends the input and sends
// a signal, and the signal can be the second to arrive. The exit code belongs to it.
func (p *prompts) awaitLateSignal() {
	if p.isTerminated() || !p.inputEnded {
		return
	}
	select {
	case p.terminated = <-p.signals.Terminate:
	case <-time.After(lateSignalLimit):
	}
}

// forgetInterrupt drops a Ctrl+C that came during a cleanup or a change of the hosts file.
// It would otherwise end the next question.
func (p *prompts) forgetInterrupt() {
	select {
	case <-p.signals.Interrupt:
	default:
	}
}

// await waits for a value or a signal.
func await[T any](p *prompts, ready <-chan T) (value T, why ending) {
	if p.isTerminated() {
		return value, terminated
	}
	select {
	case value = <-ready:
		return value, answered
	case <-p.signals.Interrupt:
		return value, interrupted
	case p.terminated = <-p.signals.Terminate:
		return value, terminated
	}
}

// line is one line of the input, or the end of the input.
type line struct {
	text string
	err  error
}

// input is the only reader of the standard input. A read cannot be cancelled, so a question
// that a signal ended leaves its read behind, and the next question takes that one.
type input struct {
	reader  *bufio.Reader
	reading <-chan line // nil when no read waits
}

func newInput(reader io.Reader) *input { return &input{reader: bufio.NewReader(reader)} }

func (i *input) next() <-chan line {
	if i.reading == nil {
		read := make(chan line, 1)
		go func() { read <- i.read() }()
		i.reading = read
	}
	return i.reading
}

// read returns an empty line for one that is longer than the buffer, because its start can
// look like an answer. The last line needs no line end.
func (i *input) read() line {
	text, err := i.reader.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		i.skipLine()
		return line{}
	}
	if len(text) > 0 {
		err = nil
	}
	return line{string(text), err}
}

// skipLine ignores the end of the input, because the next read finds it again.
func (i *input) skipLine() {
	for {
		if _, err := i.reader.ReadSlice('\n'); !errors.Is(err, bufio.ErrBufferFull) {
			return
		}
	}
}
