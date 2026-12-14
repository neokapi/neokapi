package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// dropStaleCgoOutputs removes the cgo outputs in the Go build cache whose
// //line directives name a source file that no longer exists, so the next
// load regenerates them from the files on disk.
//
// Under -trimpath the build cache keys a package's cgo output without the
// package directory, but cgo still writes the absolute source path into the
// output's //line directives (golang.org/issue/36072). Every worktree of this
// repository therefore shares one cached cgo output for core/internal/icu,
// which names the checkout that produced it. Once that checkout is removed,
// the cgocall analyzer of go vet and golangci-lint fails to open the file
// ("can't parse raw cgo file"), and every later run hits the same entry, so
// neither clearing golangci-lint's cache nor waiting makes the failure go away.
// CI checks out at one path and never meets a stale entry.
func dropStaleCgoOutputs(modDir string, env []string, tags string, patterns []string) error {
	cacheDir, err := goEnv(modDir, env, "GOCACHE")
	if err != nil || cacheDir == "" || cacheDir == "off" {
		return err
	}
	args := append([]string{"list", "-e", "-compiled", "-deps", "-test", "-tags", tags, "-json=CgoFiles,CompiledGoFiles"}, patterns...)
	cmd := exec.CommandContext(context.Background(), "go", args...)
	cmd.Dir = modDir
	cmd.Env = append(os.Environ(), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("go list -compiled: %w\n%s", err, stderr.String())
	}
	var compiled []string
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p struct{ CgoFiles, CompiledGoFiles []string }
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return fmt.Errorf("go list output: %w", err)
		}
		if len(p.CgoFiles) > 0 {
			compiled = append(compiled, p.CompiledGoFiles...)
		}
	}
	removed, err := removeStale(cacheDir, compiled)
	for _, f := range removed {
		fmt.Fprintf(os.Stderr, "tagmatrix: removed a cached cgo output that names a deleted checkout: %s\n", f)
	}
	return err
}

// removeStale removes each file under cacheDir whose //line directives name a
// source file that does not exist, and returns the files it removed. Files
// outside cacheDir are sources in a checkout and are left alone.
func removeStale(cacheDir string, files []string) ([]string, error) {
	prefix := filepath.Clean(cacheDir) + string(filepath.Separator)
	exists := map[string]bool{}
	var removed []string
	for _, f := range files {
		if !strings.HasPrefix(filepath.Clean(f), prefix) {
			continue
		}
		sources, err := lineSources(f)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return removed, err
		}
		for _, src := range sources {
			ok, seen := exists[src]
			if !seen {
				_, err := os.Stat(src)
				ok = err == nil
				exists[src] = ok
			}
			if !ok {
				if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
					return removed, err
				}
				removed = append(removed, f)
				break
			}
		}
	}
	return removed, nil
}

// lineSources returns the absolute file names the //line directives of a Go
// file point at, each once.
func lineSources(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	seen := map[string]bool{}
	var out []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		name, ok := lineDirectiveFile(sc.Text())
		if ok && filepath.IsAbs(name) && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out, sc.Err()
}

// lineDirectiveFile returns the file name of a "//line file:line" or
// "//line file:line:col" directive.
func lineDirectiveFile(line string) (string, bool) {
	rest, ok := strings.CutPrefix(line, "//line ")
	if !ok {
		return "", false
	}
	for range 2 {
		i := strings.LastIndexByte(rest, ':')
		if i < 0 {
			break
		}
		if !isDigits(rest[i+1:]) {
			break
		}
		rest = rest[:i]
	}
	if rest == "" || rest == line[len("//line "):] {
		return "", false
	}
	return rest, true
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// goEnv returns one `go env` value under the run's environment.
func goEnv(modDir string, env []string, name string) (string, error) {
	cmd := exec.CommandContext(context.Background(), "go", "env", name)
	cmd.Dir = modDir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("go env %s: %w", name, err)
	}
	return strings.TrimSpace(string(out)), nil
}
