package main

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/session"
)

func TestRun(t *testing.T) {
	const noMenu = "no menu"
	tests := map[string]struct {
		args   []string
		menu   error
		code   int
		stdout string
		// argument is what the menu gets.
		argument string
		quiet    bool
	}{
		"version":         {[]string{"-version"}, nil, 0, "dev\n", noMenu, true},
		"help":            {[]string{"-h"}, nil, 0, "", noMenu, false},
		"unknown flag":    {[]string{"-nope"}, nil, exitUsage, "", noMenu, false},
		"two files":       {[]string{"a.json", "b.json"}, nil, exitUsage, "", noMenu, false},
		"version and two": {[]string{"-version", "a.json", "b.json"}, nil, exitUsage, "", noMenu, false},
		"menu":            {nil, nil, 0, "", "", true},
		"one file":        {[]string{"a.json"}, nil, 0, "", "a.json", true},
		"no rights":       {nil, errors.New("no rights"), exitFailure, "", "", false},
		"signal":          {nil, signalError(15), 143, "", "", true},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			argument := noMenu
			menu := func(got string) error {
				argument = got
				return test.menu
			}
			code := exitCode(run(test.args, &stdout, &stderr, menu), &stderr)
			if code != test.code || stdout.String() != test.stdout || argument != test.argument {
				t.Errorf("code %d, stdout %q, argument %q", code, stdout.String(), argument)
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
	if code := exitCode(run([]string{"-version"}, brokenWriter{}, io.Discard, nil), io.Discard); code != exitFailure {
		t.Errorf("code = %d, want %d", code, exitFailure)
	}
}

// AC-16: after the window is closed, the program does not end before a slow removal.
func TestFinishStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		calls := 0
		finishStop(func() error {
			time.Sleep(time.Second)
			if calls++; calls < 4 {
				return &session.Error{Problem: session.ProblemStopTimeout}
			}
			return nil
		})
		if took := time.Since(started); took != 4*time.Second {
			t.Errorf("waited %v", took)
		}
		finishStop(func() error { return &session.Error{Problem: session.ProblemRemoval} }) // must return
	})
}

func TestWrongFlagShowsItsReasonOnce(t *testing.T) {
	var stderr bytes.Buffer
	exitCode(run([]string{"-nope"}, io.Discard, &stderr, nil), &stderr)
	if text := stderr.String(); strings.Count(text, "-nope") != 1 || !strings.Contains(text, "Usage: ") || !strings.Contains(text, "print the version") {
		t.Errorf("stderr = %q", text)
	}
}

// Without rights the program must not even look at the computer.
func TestMenuNeedsRights(t *testing.T) {
	asked := false
	find := func() (computer, error) {
		asked = true
		return computer{}, errors.New("no computer")
	}
	if err := startMenu("", false, find); err == nil || !strings.Contains(err.Error(), asAdministrator) || asked {
		t.Errorf("without rights: %v, asked = %v", err, asked)
	}
	if err := startMenu("", true, find); err == nil || !asked { // the control
		t.Errorf("with rights: %v, asked = %v", err, asked)
	}
}
