package gitauthor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/contextop"
)

// uncommitted reports the hash git blame gives a line no commit holds yet:
// all zeros, 40 digits long in a SHA-1 repository and 64 in a SHA-256 one.
func uncommitted(hash string) bool {
	return hash != "" && strings.Trim(hash, "0") == ""
}

// Item is one item of a file whose author is asked for: the key its author is
// reported under, and the texts that find the lines it sits on.
type Item struct {
	Key   string
	Texts []string
}

// File is who wrote one file, as Resolve reads it.
type File struct {
	// WrittenBy is the author of the commit that last changed the file. Nil
	// when the file has changes no commit holds: its lines are then by more
	// than one hand, and only Rows says whose each is.
	WrittenBy *contextop.Authorship
	// Rows is the author of each item whose lines say something other than
	// WrittenBy, keyed by Item.Key. An empty Authorship is an item on lines
	// no commit holds yet.
	Rows map[string]contextop.Authorship
}

// ErrNotTracked reports a file outside a git repository, or one no commit
// holds.
var ErrNotTracked = errors.New("the file is not in git history")

// Resolve reads who wrote path, and each of items, from the git history of
// the repository path sits in.
//
// An item is found on the lines that carry one of its texts: as a quoted
// string first, the way a JSON or YAML file spells it, and else as a whole
// word. The item's author is the author of the latest commit that changed
// any of those lines (git blame). An item none of whose texts appears is
// left to the file's author.
//
// It returns ErrNotTracked for a file git does not hold, and the error git
// gives when it cannot be run.
func Resolve(ctx context.Context, path string, items []Item) (File, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return File{}, err
	}
	dir, base := filepath.Dir(abs), filepath.Base(abs)
	head, err := gitOut(ctx, dir, "log", "-1", "--format=%H", "--", base)
	if err != nil {
		if errors.Is(err, errNotRepo) {
			return File{}, ErrNotTracked
		}
		return File{}, err
	}
	head = bytes.TrimSpace(head)
	if len(head) == 0 {
		return File{}, ErrNotTracked
	}
	lines, err := blame(ctx, dir, base)
	if err != nil {
		return File{}, err
	}
	commits := map[string]contextop.Authorship{}
	times := map[string]int64{}
	author := func(hash string) (contextop.Authorship, error) {
		if uncommitted(hash) {
			return contextop.Authorship{}, nil
		}
		if a, ok := commits[hash]; ok {
			return a, nil
		}
		c, err := readCommit(ctx, dir, hash)
		if err != nil {
			return contextop.Authorship{}, err
		}
		a := Attribute(c)
		commits[hash], times[hash] = a, c.Time
		return a, nil
	}

	var out File
	dirty := false
	for _, l := range lines {
		if uncommitted(l.hash) {
			dirty = true
			break
		}
	}
	if !dirty {
		a, err := author(string(head))
		if err != nil {
			return File{}, err
		}
		out.WrittenBy = &a
	}
	for _, it := range items {
		hash, ok := latestLine(lines, it.Texts, times, author)
		if !ok {
			continue
		}
		a, err := author(hash)
		if err != nil {
			return File{}, err
		}
		if out.WrittenBy != nil && a == *out.WrittenBy {
			continue
		}
		if out.Rows == nil {
			out.Rows = map[string]contextop.Authorship{}
		}
		out.Rows[it.Key] = a
	}
	return out, nil
}

// blamedLine is one line of a file, with the commit that last changed it.
type blamedLine struct {
	hash string
	text string
}

// latestLine is the commit of the latest-changed line that carries one of
// texts: lines carrying a text as a quoted string, or failing that as a whole
// word. A line no commit holds is the latest of all. ok is false when no line
// carries any text.
func latestLine(lines []blamedLine, texts []string, times map[string]int64, author func(string) (contextop.Authorship, error)) (string, bool) {
	var hits []string
	for _, match := range []func(line, text string) bool{quoted, wholeWord} {
		for _, l := range lines {
			for _, t := range texts {
				if t != "" && match(l.text, t) {
					hits = append(hits, l.hash)
					break
				}
			}
		}
		if len(hits) > 0 {
			break
		}
	}
	if len(hits) == 0 {
		return "", false
	}
	best := ""
	for _, h := range hits {
		if uncommitted(h) {
			return h, true
		}
		if _, err := author(h); err != nil {
			continue
		}
		if best == "" || times[h] > times[best] {
			best = h
		}
	}
	return best, best != ""
}

// quoted reports whether line carries text as a quoted string, in the
// spelling JSON gives it or between single quotes.
func quoted(line, text string) bool {
	enc, err := json.Marshal(text)
	if err == nil && strings.Contains(line, string(enc)) {
		return true
	}
	return strings.Contains(line, `"`+text+`"`) || strings.Contains(line, "'"+text+"'")
}

// wholeWord reports whether line carries text with no letter or digit on
// either side.
func wholeWord(line, text string) bool {
	for i := 0; ; {
		j := strings.Index(line[i:], text)
		if j < 0 {
			return false
		}
		start, end := i+j, i+j+len(text)
		before, _ := utf8.DecodeLastRuneInString(line[:start])
		after, _ := utf8.DecodeRuneInString(line[end:])
		if (start == 0 || !isWord(before)) && (end == len(line) || !isWord(after)) {
			return true
		}
		i = start + 1
	}
}

func isWord(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }

// blame reads the commit that last changed each line of file.
func blame(ctx context.Context, dir, file string) ([]blamedLine, error) {
	out, err := gitOut(ctx, dir, "blame", "--porcelain", "--", file)
	if err != nil {
		return nil, err
	}
	var lines []blamedLine
	hash := ""
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if text, ok := strings.CutPrefix(line, "\t"); ok {
			lines = append(lines, blamedLine{hash: hash, text: text})
			continue
		}
		// A header line opens each group: "<hash> <orig> <final> [<count>]".
		if f := strings.Fields(line); len(f) >= 3 && (len(f[0]) == 40 || len(f[0]) == 64) && isHex(f[0]) {
			hash = f[0]
		}
	}
	return lines, sc.Err()
}

func isHex(s string) bool {
	for _, r := range s {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return false
		}
	}
	return true
}

// readCommit reads the author, time and message of one commit.
func readCommit(ctx context.Context, dir, hash string) (Commit, error) {
	out, err := gitOut(ctx, dir, "show", "-s", "--format=%an%x00%ae%x00%ct%x00%B", hash)
	if err != nil {
		return Commit{}, err
	}
	parts := strings.SplitN(string(out), "\x00", 4)
	if len(parts) != 4 {
		return Commit{}, fmt.Errorf("read commit %s: unexpected output", hash)
	}
	t, _ := strconv.ParseInt(strings.TrimSpace(parts[2]), 10, 64)
	return Commit{Hash: hash, AuthorName: parts[0], AuthorEmail: parts[1], Time: t, Message: parts[3]}, nil
}

// errNotRepo reports a directory outside any git repository.
var errNotRepo = errors.New("not a git repository")

// gitOut runs git in dir and returns what it wrote. A directory outside any
// repository, or a machine without git, is errNotRepo.
func gitOut(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	// Reading history never asks for credentials, never fetches an object a
	// partial clone left out (the read fails instead, and the file carries
	// no authorship), and takes no lock another git command could be waiting
	// on.
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_OPTIONAL_LOCKS=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if errors.Is(err, exec.ErrNotFound) || strings.Contains(msg, "not a git repository") ||
			strings.Contains(msg, "does not have any commits yet") {
			return nil, errNotRepo
		}
		if msg != "" {
			return nil, fmt.Errorf("git %s: %w: %s", args[0], err, msg)
		}
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return out, nil
}
