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
)

var (
	errUsage      = errors.New("incorrect usage")
	errIncomplete = errors.New("the Go version is not complete; use the released program")
)

func main() {
	os.Exit(exitCode(run(os.Args[1:], os.Stdout, os.Stderr), os.Stderr))
}

// exitCode prints a failure once and returns the code for the shell.
func exitCode(err error, stderr io.Writer) int {
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return 0
	}
	fmt.Fprintf(stderr, "ERROR: %v\n", err)
	if errors.Is(err, errUsage) {
		return exitUsage
	}
	return exitFailure
}

// run holds everything that a test needs to control.
func run(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("nms-expeditions-online", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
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
	return errIncomplete
}
