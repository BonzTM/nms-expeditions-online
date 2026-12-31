package main

import (
	"bytes"
	"errors"
	"testing"
)

func TestRun(t *testing.T) {
	tests := map[string]struct {
		args   []string
		code   int
		stdout string
		quiet  bool
	}{
		"version":         {[]string{"-version"}, 0, "dev\n", true},
		"help":            {[]string{"-h"}, 0, "", false},
		"unknown flag":    {[]string{"-nope"}, exitUsage, "", false},
		"two files":       {[]string{"a.json", "b.json"}, exitUsage, "", false},
		"version and two": {[]string{"-version", "a.json", "b.json"}, exitUsage, "", false},
		"no menu yet":     {nil, exitFailure, "", false},
		"one file":        {[]string{"a.json"}, exitFailure, "", false},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := exitCode(run(test.args, &stdout, &stderr), &stderr)
			if code != test.code || stdout.String() != test.stdout {
				t.Errorf("code %d, stdout %q; want %d, %q", code, stdout.String(), test.code, test.stdout)
			}
			if quiet := stderr.Len() == 0; quiet != test.quiet {
				t.Errorf("stderr = %q", stderr.String())
			}
		})
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestVersionReportsWriteFailure(t *testing.T) {
	var stderr bytes.Buffer
	if code := exitCode(run([]string{"-version"}, brokenWriter{}, &stderr), &stderr); code != exitFailure {
		t.Errorf("code = %d, want %d", code, exitFailure)
	}
}
