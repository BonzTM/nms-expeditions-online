// The game trusts the Windows store, so the self-test must do that too. Without this line,
// SSL_CERT_FILE replaces the store since Go 1.27. See also ignoreEnvironment.
//go:debug x509sslcertoverrideplatform=0

// Command nms-expeditions-online lets a player use an old expedition of No Man's Sky
// online.
//
//	nms-expeditions-online [-version] [expedition file]
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

// version is set by the release build: -ldflags "-X main.version=2.0.0".
var version = "dev"

const (
	exitFailure = 1
	exitUsage   = 2
	exitSignal  = 128 // plus the number of the signal
)

var errUsage = errors.New("incorrect usage")

// signalError means that a signal ended the program after a complete cleanup.
type signalError int

func (e signalError) Error() string { return fmt.Sprintf("ended by signal %d", int(e)) }

func main() { os.Exit(execute(os.Args[1:], runMenu)) }

// execute is the whole program. Only a test gives another menu.
func execute(args []string, menu func(argument string) error) int {
	err := ignoreEnvironment()
	if err == nil {
		err = run(args, os.Stdout, os.Stderr, menu)
	}
	return exitCode(err, os.Stderr)
}

// ignoreEnvironment removes the variables that change which authorities this program
// trusts. It has root rights, and the variables can come from a user without them.
//
// The first two are read when the roots are loaded. GODEBUG is stronger than the go:debug
// line, and the runtime reads it before main. Its removal gives each setting the value of
// the build again, except fips140, tlskex and tlsauth. Those can only refuse algorithms.
func ignoreEnvironment() error {
	for _, name := range []string{"SSL_CERT_FILE", "SSL_CERT_DIR", "GODEBUG"} {
		if err := os.Unsetenv(name); err != nil {
			return fmt.Errorf("ignore the variable %s: %w", name, err)
		}
	}
	return nil
}

// exitCode prints a failure once and returns the code for the shell.
func exitCode(err error, stderr io.Writer) int {
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if ended, ok := errors.AsType[signalError](err); ok {
		return exitSignal + int(ended)
	}
	fmt.Fprintf(stderr, "ERROR: %v\n", err)
	if errors.Is(err, errUsage) {
		return exitUsage
	}
	return exitFailure
}

// run reads the arguments and starts the menu with the expedition file, or with "".
func run(args []string, stdout, stderr io.Writer, menu func(argument string) error) error {
	flags := flag.NewFlagSet("nms-expeditions-online", flag.ContinueOnError)
	flags.SetOutput(io.Discard) // exitCode prints the reason
	flags.Usage = func() {
		flags.SetOutput(stderr)
		fmt.Fprintln(stderr, "Usage: nms-expeditions-online [-version] [expedition file]")
		flags.PrintDefaults()
	}
	showVersion := flags.Bool("version", false, "print the version and exit")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return fmt.Errorf("%w: %w", errUsage, err)
	}
	if flags.NArg() > 1 {
		return fmt.Errorf("%w: expected at most one expedition file, got %d", errUsage, flags.NArg())
	}
	if *showVersion {
		if _, err := fmt.Fprintln(stdout, version); err != nil {
			return fmt.Errorf("write the version: %w", err)
		}
		return nil
	}
	return menu(flags.Arg(0))
}
