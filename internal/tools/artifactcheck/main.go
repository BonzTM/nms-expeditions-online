// Command artifactcheck proves AC-25 and AC-26 for the files that a release publishes.
//
//	artifactcheck <linux file> <windows file>
package main

import (
	"errors"
	"fmt"
	"os"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: artifactcheck <linux file> <windows file>")
		os.Exit(2)
	}
	err := errors.Join(
		report("linux/amd64, static", os.Args[1], checkELF),
		report("windows/amd64, only DLLs of Windows, asks for administrator rights", os.Args[2], checkPE),
	)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func report(claim, path string, check func(string) error) error {
	if err := check(path); err != nil {
		return fmt.Errorf("FAIL %s: %w", path, err)
	}
	if _, err := fmt.Printf("PASS %s: %s\n", path, claim); err != nil {
		return fmt.Errorf("write the result: %w", err)
	}
	return nil
}
