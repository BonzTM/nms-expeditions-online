//go:build linux

// The program checks files and runs only on Linux, so its tests need no second system.

package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const command = "../../../cmd/nms-expeditions-online"

// build compiles the program and returns the path of the file.
func build(t *testing.T, system, arch string, flags ...string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "program")
	args := append([]string{"build", "-o", out}, flags...)
	cmd := exec.CommandContext(t.Context(), "go", append(args, ".")...)
	cmd.Dir = command
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+system, "GOARCH="+arch)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, output)
	}
	return out
}

// withoutResources returns the flag that hides the .syso from a build.
func withoutResources(t *testing.T) string {
	t.Helper()
	resources, err := filepath.Abs(filepath.Join(command, "rsrc_windows_amd64.syso"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(resources); err != nil {
		t.Fatal(err)
	}
	overlay, err := json.Marshal(map[string]map[string]string{"Replace": {resources: ""}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "overlay.json")
	if err := os.WriteFile(path, overlay, 0o600); err != nil {
		t.Fatal(err)
	}
	return "-overlay=" + path
}

// AC-25
func TestCheckELF(t *testing.T) {
	if err := checkELF(build(t, "linux", "amd64")); err != nil {
		t.Errorf("the program is refused: %v", err)
	}
	if err := checkELF(build(t, "linux", "amd64", "-buildmode=pie")); !errors.Is(err, errDynamic) {
		t.Errorf("a file with an interpreter: %v", err)
	}
	if err := checkELF(build(t, "linux", "arm64")); err == nil {
		t.Error("a file for arm64 is accepted")
	}
}

// AC-25 and the manifest of AC-26
func TestCheckPE(t *testing.T) {
	good := build(t, "windows", "amd64")
	if err := checkPE(good); err != nil {
		t.Errorf("the program is refused: %v", err)
	}
	if err := checkPE(build(t, "windows", "amd64", withoutResources(t))); !errors.Is(err, errNoManifest) {
		t.Errorf("a file without the .syso: %v", err)
	}
	if err := checkPE(build(t, "windows", "arm64")); err == nil {
		t.Error("a file for arm64 is accepted")
	}
	if err := checkPE(build(t, "windows", "amd64", "-ldflags=-H windowsgui")); err == nil {
		t.Error("a file without a console is accepted")
	}
	for name, change := range map[string][2]string{
		"foreign DLL":     {"kernel32.dll", "python32.dll"},
		"no elevation":    {`level="requireAdministrator"`, `level="asInvoker"           `},
		"broken manifest": {"</assembly>", "</assembl >"},
	} {
		if err := checkPE(patch(t, good, change[0], change[1])); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// patch replaces text of equal length in a copy of a file.
func patch(t *testing.T, path, from, to string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(from) != len(to) || !strings.Contains(string(data), from) {
		t.Fatalf("cannot replace %q with %q", from, to)
	}
	out := filepath.Join(t.TempDir(), "patched")
	if err := os.WriteFile(out, []byte(strings.ReplaceAll(string(data), from, to)), 0o600); err != nil {
		t.Fatal(err)
	}
	return out
}
