package console_test

import (
	"os"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

// A selection in a Windows console blocks every write. The proxy must answer the game
// then, and Ctrl+C or a closed window must still remove the certificate.
func TestBlockedConsole(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := launch(t, setup{files: oneFile, installed: true})
		p.enter("2")
		p.expect(ready)
		release := p.window.block()
		const count = 100_000
		started := time.Now()
		for range count {
			p.out.Log(strings.Repeat("x", 100)) // blocks the test when Log waits for the window
		}
		p.terminate <- syscall.SIGTERM
		synctest.Wait()
		if p.proxy.isRunning() {
			t.Error("the blocked window kept the proxy")
		}
		time.Sleep(10 * time.Second)
		if !p.hasEnded() || time.Since(started) != 10*time.Second {
			t.Error("the blocked window kept the program")
		}
		release()
		synctest.Wait()
		p.expect("xxx\n", "  ... and ", " more lines\n", "Goodbye!")
		if size := len(p.output()); size > 200_000 {
			t.Errorf("%d bytes waited for the window", size)
		}
	})
}

func TestLogIsOnePrintableLine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := launch(t, setup{files: oneFile})
		p.out.Log("GET /a\x1b[2J\r\nb é \u202e " + string(rune(0x9b)))
		p.expect("  GET /a?[2J??b é ? ?\n")
		p.out.Log(strings.Repeat("y", 1000))
		p.expect("  " + strings.Repeat("y", 300) + "...\n")
	})
}

// A closed terminal makes every write fail. The cleanup must continue.
func TestBrokenConsole(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := launch(t, setup{files: oneFile, installed: true})
		p.enter("2")
		p.expect(ready)
		p.window.broken = true
		p.closeInput()
		p.expectEnd(nil)
		if p.proxy.isRunning() {
			t.Error("the proxy still runs")
		}
	})
}

// A script that writes endless answers must not fill the memory while nobody reads.
func TestQuestionWaitsForTheWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := launch(t, setup{files: oneFile})
		release := p.window.block()
		p.write(strings.Repeat("9\n", 1000))
		before := len(p.output())
		p.interrupt <- os.Interrupt // a signal still ends the question
		time.Sleep(time.Minute)
		if !p.hasEnded() {
			t.Error("the blocked window kept the program")
		}
		release()
		p.closeInput()
		synctest.Wait()
		if got := len(p.output()) - before; got > 2000 {
			t.Errorf("%d bytes waited for the window", got)
		}
	})
}
