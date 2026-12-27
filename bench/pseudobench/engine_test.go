package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeKapi writes a program that records its HOME and its KAPI_DATA_DIR in a
// file on each start, and returns the paths of the program and of the file.
func fakeKapi(t *testing.T) (bin, record string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the recording program is a shell script")
	}
	dir := t.TempDir()
	bin = filepath.Join(dir, "kapi")
	record = filepath.Join(dir, "starts")
	script := "#!/bin/sh\necho \"$HOME|$KAPI_DATA_DIR\" >> '" + record + "'\necho '{\"version\": \"9.9.9\"}'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, record
}

// The version calls and the measured runs of kapi all use one folder that is
// removed when the run ends, also when the run fails. The recording program
// writes no output file, so this run fails.
func TestRunBenchmarksIsolatesKapiAndLeavesNoFolder(t *testing.T) {
	bin, record := fakeKapi(t)
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	cfg := benchConfig(t)
	cfg.KapiBin = bin

	_, err := runBenchmarks(cfg)
	var none *NoSuccessfulFilesError
	if !errors.As(err, &none) {
		t.Fatalf("got %v, want NoSuccessfulFilesError", err)
	}

	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	starts := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(starts) < 2 {
		t.Fatalf("got %d starts, want a version call and a measured run", len(starts))
	}
	for _, start := range starts {
		home, dataDir, _ := strings.Cut(start, "|")
		if filepath.Dir(home) != temp {
			t.Errorf("HOME = %q, want a folder in %q", home, temp)
		}
		if !strings.HasPrefix(dataDir, home) {
			t.Errorf("KAPI_DATA_DIR = %q, want a folder under %q", dataDir, home)
		}
		if start != starts[0] {
			t.Errorf("got two folders in one run: %q and %q", starts[0], start)
		}
	}

	left, err := os.ReadDir(temp)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range left {
		t.Errorf("the run left %s in the temporary directory", entry.Name())
	}
}

// Git needs the user's configuration, so runCommand passes the environment on
// unchanged.
func TestRunCommandInheritsTheEnvironment(t *testing.T) {
	bin, record := fakeKapi(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("KAPI_DATA_DIR", "")

	if _, err := runCommand(bin); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.TrimSpace(string(data)), home+"|"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
