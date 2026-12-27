// Command migrationguard fails a change whose migrations disagree with
// origin/main's: a list in the working tree and the same list on origin/main
// carrying one version under two names, or a version the committed migration
// ledger files (core/storage, bowrain/storage) list on origin/main whose name
// or identity differs here, or a ledger file that has one key twice. The ledger
// files are written by the runners themselves (make migration-ledger), so they
// cover every list however it is built, a spliced range included, and pin each
// shipped migration's identity: an edit to a shipped migration fails here
// before it merges. Two branches that each append "the next version" pass every
// test on their own and collide once both merge; the database records whichever
// ran first and skips the other for good.
//
// It reads every Go file that declares a []storage.Migration literal, at the
// working tree and at origin/main (fetched shallowly when the checkout lacks
// it), parses each list with go/parser and compares the lists by name.
//
// It reports only what this change did. A version is compared at three
// points: here, on origin/main, and where the change left main (the merge
// base, or in a pull request's CI checkout the merge commit's first parent).
// A version that is the same here as where the change left main was not
// touched by it, so a branch behind main does not fail for a migration main
// added since. Without that point it compares here with origin/main alone.
//
// It cannot see a collision that reaches main after it ran: a change checked
// against an older main can still merge into one that took the same number
// since. The migration runner is what protects a database. It records each
// migration's name and identity and refuses to start when the code
// disagrees (core/storage.CheckLedger), so a deploy that would skip a
// migration stops before it serves.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
)

const mainRef = "origin/main"

func main() {
	selfTest := flag.Bool("self-test", false, "prove the comparison on fixtures and exit")
	flag.Parse()
	if *selfTest {
		if err := runSelfTest(); err != nil {
			fmt.Fprintln(os.Stderr, "migrationguard self-test:", err)
			os.Exit(1)
		}
		fmt.Println("migrationguard self-test: ok")
		return
	}
	if top, err := git("rev-parse", "--show-toplevel"); err == nil {
		if err := os.Chdir(strings.TrimSpace(top)); err != nil {
			fmt.Fprintln(os.Stderr, "migrationguard:", err)
			os.Exit(1)
		}
	}
	problems, err := check()
	if err != nil {
		fmt.Fprintln(os.Stderr, "migrationguard:", err)
		os.Exit(1)
	}
	if len(problems) > 0 {
		fmt.Fprintln(os.Stderr, "migration versions collide with "+mainRef+":")
		for _, p := range problems {
			fmt.Fprintln(os.Stderr, "  "+p)
		}
		fmt.Fprintln(os.Stderr, "Merge "+mainRef+" and give your migrations the next free versions.")
		os.Exit(1)
	}
	fmt.Println("migrationguard: no migration version collides with " + mainRef)
}

// check compares every migration list in the working tree with origin/main's.
func check() ([]string, error) {
	if err := ensureMain(); err != nil {
		return nil, err
	}
	base := forkPoint()
	if base == "" {
		fmt.Println("migrationguard: no point where this change left " + mainRef + "; comparing with " + mainRef + " alone")
	}
	files, err := migrationFiles()
	if err != nil {
		return nil, err
	}
	var problems []string
	for _, f := range files {
		here, err := os.ReadFile(f)
		if err != nil {
			continue // removed in the working tree: nothing of it can collide
		}
		there, err := git("show", mainRef+":"+f)
		if err != nil {
			continue // new in this change: nothing on main to collide with
		}
		hereLists, err := parseLists(f, here)
		if err != nil {
			return nil, err
		}
		thereLists, err := parseLists(f, []byte(there))
		if err != nil {
			return nil, err
		}
		var baseLists map[string]map[int]entry
		if base != "" {
			baseLists = map[string]map[int]entry{} // absent at the fork point: every version is this change's
			if src, err := git("show", base+":"+f); err == nil {
				if baseLists, err = parseLists(f, []byte(src)); err != nil {
					return nil, err
				}
			}
		}
		problems = append(problems, compare(f, hereLists, thereLists, baseLists)...)
	}
	for _, f := range ledgerFiles {
		here, err := os.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", f, err)
		}
		if double, err := doubleKeys(here); err != nil {
			return nil, fmt.Errorf("read %s: %w", f, err)
		} else if len(double) > 0 {
			return nil, fmt.Errorf("%s has a key twice, and a JSON reader keeps only the last one: %s. Run make migration-ledger", f, strings.Join(double, ", "))
		}
		there, err := git("show", mainRef+":"+f)
		if err != nil {
			continue // not on main yet
		}
		var atBase []byte
		if base != "" {
			atBase = []byte("{}")
			if src, err := git("show", base+":"+f); err == nil {
				atBase = []byte(src)
			}
		}
		p, err := compareLedgers(f, here, []byte(there), atBase)
		if err != nil {
			return nil, err
		}
		problems = append(problems, p...)
	}
	return problems, nil
}

// doubleKeys returns the path of each key that an object of the document has
// more than once. A merge can leave a version in a ledger file twice, and
// json.Unmarshal reads such a file without an error.
func doubleKeys(b []byte) ([]string, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	var double []string
	var value func(path string) error
	value = func(path string) error {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch tok {
		case json.Delim('{'):
			seen := map[string]bool{}
			for dec.More() {
				key, err := dec.Token()
				if err != nil {
					return err
				}
				name, _ := key.(string)
				at := strings.TrimPrefix(path+" "+name, " ")
				if seen[name] {
					double = append(double, at)
				}
				seen[name] = true
				if err := value(at); err != nil {
					return err
				}
			}
		case json.Delim('['):
			for dec.More() {
				if err := value(path); err != nil {
					return err
				}
			}
		default:
			return nil
		}
		_, err = dec.Token() // the closing delimiter
		return err
	}
	err := value("")
	return double, err
}

// forkPoint is the commit where this change left origin/main, or "" when it
// cannot be found. In a pull request's CI checkout HEAD is the merge commit
// and its first parent is main as the merge saw it; the commit object names
// that parent even in a depth-1 checkout, which lacks the parent itself.
// Elsewhere it is the merge base of HEAD and origin/main.
func forkPoint() string {
	if os.Getenv("GITHUB_ACTIONS") == "true" && os.Getenv("GITHUB_EVENT_NAME") == "pull_request" {
		raw, err := git("cat-file", "-p", "HEAD")
		if err != nil {
			return ""
		}
		for line := range strings.SplitSeq(raw, "\n") {
			if line == "" {
				break
			}
			if parent, ok := strings.CutPrefix(line, "parent "); ok {
				if _, err := git("cat-file", "-e", parent+"^{commit}"); err != nil {
					if _, err := git("fetch", "--quiet", "--no-tags", "--depth=1", "origin", parent); err != nil {
						return ""
					}
				}
				return parent
			}
		}
		return ""
	}
	out, err := git("merge-base", "HEAD", mainRef)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// ledgerFiles are the committed migration ledger files.
var ledgerFiles = []string{"core/storage/migration_ledger.json", "bowrain/storage/migration_ledger.json"}

type shipped struct {
	Description string `json:"description"`
	Identity    string `json:"identity"`
}

// compareLedgers reports each version origin/main's ledger file lists that
// this change drops, renames or gives another identity. atBase is the ledger
// file where the change left main; a version the same here as there was not
// touched by the change. A nil atBase compares here with main alone.
func compareLedgers(file string, here, there, atBase []byte) ([]string, error) {
	var h, m, b map[string]map[string]shipped
	if err := json.Unmarshal(here, &h); err != nil {
		return nil, fmt.Errorf("read %s: %w", file, err)
	}
	if err := json.Unmarshal(there, &m); err != nil {
		return nil, fmt.Errorf("read %s on %s: %w", file, mainRef, err)
	}
	if atBase != nil {
		if err := json.Unmarshal(atBase, &b); err != nil {
			return nil, fmt.Errorf("read %s where the change left %s: %w", file, mainRef, err)
		}
	}
	var problems []string
	ledgers := make([]string, 0, len(m))
	for l := range m {
		ledgers = append(ledgers, l)
	}
	sort.Strings(ledgers)
	for _, l := range ledgers {
		versions := make([]string, 0, len(m[l]))
		for v := range m[l] {
			versions = append(versions, v)
		}
		sort.Slice(versions, func(i, j int) bool {
			a, _ := strconv.Atoi(versions[i])
			b, _ := strconv.Atoi(versions[j])
			return a < b
		})
		for _, v := range versions {
			want := m[l][v]
			got, ok := h[l][v]
			if atBase != nil {
				if before, was := b[l][v]; was == ok && before == got {
					continue // untouched by this change: main moved since
				}
			}
			switch {
			case !ok:
				problems = append(problems, fmt.Sprintf("%s: %s version %s (%q) is on %s and not here", file, l, v, want.Description, mainRef))
			case got.Description != want.Description:
				problems = append(problems, fmt.Sprintf("%s: %s version %s is %q here and %q on %s", file, l, v, got.Description, want.Description, mainRef))
			case got.Identity != want.Identity:
				problems = append(problems, fmt.Sprintf("%s: %s version %s (%q) has identity %s here and shipped with %s on %s: a shipped migration was edited", file, l, v, want.Description, got.Identity, want.Identity, mainRef))
			}
		}
	}
	return problems, nil
}

// ensureMain makes origin/main readable; a shallow CI checkout lacks it.
// The fetch keeps the repository's depth: --depth=1 only in a repository that
// is already shallow, so a full clone, and every worktree sharing its object
// store, stays full.
func ensureMain() error {
	if _, err := git("rev-parse", "--verify", "--quiet", mainRef); err == nil {
		return nil
	}
	args := []string{"fetch", "--no-tags"}
	if out, err := git("rev-parse", "--is-shallow-repository"); err == nil && strings.TrimSpace(out) == "true" {
		args = append(args, "--depth=1")
	}
	args = append(args, "origin", "+refs/heads/main:refs/remotes/origin/main")
	if _, err := git(args...); err != nil {
		return fmt.Errorf("fetch %s: %w", mainRef, err)
	}
	return nil
}

// migrationFiles names every Go file, outside tests, that declares a
// migration list in the working tree or on origin/main.
func migrationFiles() ([]string, error) {
	seen := map[string]bool{}
	for _, args := range [][]string{
		{"grep", "-l", "--", "storage.Migration{", "--", "*.go"},
		{"grep", "-l", "--", "storage.Migration{", mainRef, "--", "*.go"},
	} {
		out, err := git(args...)
		if err != nil && out == "" {
			continue // no match is exit status 1
		}
		for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
			line = strings.TrimPrefix(line, mainRef+":")
			if line != "" && !strings.HasSuffix(line, "_test.go") {
				seen[line] = true
			}
		}
	}
	files := make([]string, 0, len(seen))
	for f := range seen {
		files = append(files, f)
	}
	sort.Strings(files)
	return files, nil
}

func git(args ...string) (string, error) {
	cmd := exec.CommandContext(context.Background(), "git", args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// entry is one migration of a list: its name, or that its version is retired.
type entry struct {
	description string
	retired     bool
}

// parseLists reads every []storage.Migration (or []Migration) literal in a
// Go file, keyed by the variable or function that holds it, and the order
// within that holder.
func parseLists(name string, src []byte) (map[string]map[int]entry, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	lists := map[string]map[int]entry{}
	counts := map[string]int{}
	for _, decl := range file.Decls {
		holder := ""
		switch d := decl.(type) {
		case *ast.FuncDecl:
			holder = "func " + d.Name.Name
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				if vs, ok := spec.(*ast.ValueSpec); ok && len(vs.Names) > 0 {
					holder = "var " + vs.Names[0].Name
				}
			}
		}
		ast.Inspect(decl, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok || !isMigrationSlice(lit.Type) {
				return true
			}
			key := fmt.Sprintf("%s#%d", holder, counts[holder])
			counts[holder]++
			lists[key] = readList(lit)
			return false
		})
	}
	return lists, nil
}

func isMigrationSlice(t ast.Expr) bool {
	arr, ok := t.(*ast.ArrayType)
	if !ok || arr.Len != nil {
		return false
	}
	switch e := arr.Elt.(type) {
	case *ast.SelectorExpr:
		return e.Sel.Name == "Migration"
	case *ast.Ident:
		return e.Name == "Migration"
	}
	return false
}

func readList(lit *ast.CompositeLit) map[int]entry {
	out := map[int]entry{}
	for _, elt := range lit.Elts {
		m, ok := elt.(*ast.CompositeLit)
		if !ok {
			continue
		}
		version := -1
		var e entry
		for _, f := range m.Elts {
			kv, ok := f.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, _ := kv.Key.(*ast.Ident)
			if key == nil {
				continue
			}
			switch key.Name {
			case "Version":
				if b, ok := kv.Value.(*ast.BasicLit); ok && b.Kind == token.INT {
					version, _ = strconv.Atoi(b.Value)
				}
			case "Description":
				e.description = stringValue(kv.Value)
			case "Retired":
				if id, ok := kv.Value.(*ast.Ident); ok && id.Name == "true" {
					e.retired = true
				}
			}
		}
		if version >= 0 {
			out[version] = e
		}
	}
	return out
}

// stringValue is a string literal's value, or a concatenation of literals.
func stringValue(e ast.Expr) string {
	switch v := e.(type) {
	case *ast.BasicLit:
		if s, err := strconv.Unquote(v.Value); err == nil {
			return s
		}
		return v.Value
	case *ast.BinaryExpr:
		return stringValue(v.X) + stringValue(v.Y)
	}
	return fmt.Sprintf("%T", e)
}

// compare reports each version a list carries here and on main under two
// names. A version main retired and this change still applies (or the other
// way round) is a collision too. base holds the lists where the change left
// main; a version the same here as there was not touched by the change. A nil
// base compares here with main alone.
func compare(file string, here, there, base map[string]map[int]entry) []string {
	var problems []string
	keys := make([]string, 0, len(here))
	for k := range here {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		mainList, ok := there[k]
		if !ok {
			continue
		}
		versions := make([]int, 0, len(here[k]))
		for v := range here[k] {
			versions = append(versions, v)
		}
		sort.Ints(versions)
		for _, v := range versions {
			h := here[k][v]
			m, ok := mainList[v]
			if !ok || h == m {
				continue
			}
			if base != nil {
				if before, was := base[k][v]; was && before == h {
					continue // untouched by this change: main changed it since
				}
			}
			problems = append(problems, fmt.Sprintf("%s (%s): version %d is %s here and %s on %s", file, k, v, describe(h), describe(m), mainRef))
		}
	}
	return problems
}

func describe(e entry) string {
	if e.retired {
		return "retired"
	}
	return strconv.Quote(e.description)
}

func runSelfTest() error {
	const mainSrc = `package p
var Migrations = []storage.Migration{
	{Version: 1, Description: "create a", SQL: "x"},
	{Version: 2, Description: "context session holds keyed by the item's parts"},
}`
	const branchSrc = `package p
var Migrations = []storage.Migration{
	{Version: 1, Description: "create a", SQL: "x"},
	{Version: 2, Description: "the agent host a review decision was recorded from"},
}`
	const appendedSrc = `package p
var Migrations = []storage.Migration{
	{Version: 1, Description: "create a", SQL: "x"},
	{Version: 2, Description: "context session holds keyed by the item's parts"},
	{Version: 3, Description: "the agent host " + "a review decision was recorded from"},
}`
	there, err := parseLists("main.go", []byte(mainSrc))
	if err != nil {
		return err
	}
	collided, err := parseLists("branch.go", []byte(branchSrc))
	if err != nil {
		return err
	}
	appended, err := parseLists("appended.go", []byte(appendedSrc))
	if err != nil {
		return err
	}
	if got := compare("f.go", collided, there, nil); len(got) != 1 || !strings.Contains(got[0], "version 2 is \"the agent host a review decision was recorded from\" here and \"context session holds keyed by the item's parts\"") {
		return fmt.Errorf("a reused version was not reported: %q", got)
	}
	if got := compare("f.go", appended, there, nil); len(got) != 0 {
		return fmt.Errorf("a migration appended after main's was reported: %q", got)
	}
	if appended["var Migrations#0"][3].description != "the agent host a review decision was recorded from" {
		return fmt.Errorf("a concatenated description was misread: %q", appended["var Migrations#0"][3].description)
	}

	mainLedger := []byte(`{"store_schema_migrations": {"63": {"description": "the reasons", "identity": "aaa"}, "64": {"description": "holds", "identity": "bbb"}}}`)
	for name, tc := range map[string]struct {
		here string
		want string
	}{
		"an edited migration": {`{"store_schema_migrations": {"63": {"description": "the reasons", "identity": "zzz"}, "64": {"description": "holds", "identity": "bbb"}}}`, "version 63 (\"the reasons\") has identity zzz here and shipped with aaa"},
		"a reused version":    {`{"store_schema_migrations": {"63": {"description": "the reasons", "identity": "aaa"}, "64": {"description": "the agent host", "identity": "ccc"}}}`, "version 64 is \"the agent host\" here and \"holds\""},
		"a dropped version":   {`{"store_schema_migrations": {"63": {"description": "the reasons", "identity": "aaa"}}}`, "version 64 (\"holds\") is on origin/main and not here"},
	} {
		got, err := compareLedgers("l.json", []byte(tc.here), mainLedger, nil)
		if err != nil {
			return err
		}
		if len(got) != 1 || !strings.Contains(got[0], tc.want) {
			return fmt.Errorf("%s was not reported: %q", name, got)
		}
	}
	appendedLedger := `{"store_schema_migrations": {"63": {"description": "the reasons", "identity": "aaa"}, "64": {"description": "holds", "identity": "bbb"}, "65": {"description": "new", "identity": "ddd"}}}`
	if got, err := compareLedgers("l.json", []byte(appendedLedger), mainLedger, nil); err != nil || len(got) != 0 {
		return fmt.Errorf("an appended version was reported: %q: %w", got, err)
	}
	twice := `{"a": {"9": {"names": ["x"]}, "10": {"names": ["y", "y"]}, "11": {}, "10": {"names": ["y"]}}, "b": {"10": {}}}`
	if got, err := doubleKeys([]byte(twice)); err != nil || len(got) != 1 || got[0] != "a 10" {
		return fmt.Errorf("a version listed twice was not reported: %q: %w", got, err)
	}
	if got, err := doubleKeys(mainLedger); err != nil || len(got) != 0 {
		return fmt.Errorf("a ledger with each version once was reported: %q: %w", got, err)
	}
	return selfTestForkPoint(there, collided)
}

// selfTestForkPoint proves the three-way comparison: a branch behind main
// passes when main added or changed a version since it left, and a change
// that touched a version still fails.
func selfTestForkPoint(mainLists, collided map[string]map[int]entry) error {
	const oldSrc = `package p
var Migrations = []storage.Migration{
	{Version: 1, Description: "create a", SQL: "x"},
}`
	old, err := parseLists("old.go", []byte(oldSrc))
	if err != nil {
		return err
	}
	// The branch left main at old and took version 2 for itself; main took it too.
	if got := compare("f.go", collided, mainLists, old); len(got) != 1 {
		return fmt.Errorf("a version both sides added since the fork was not reported: %q", got)
	}
	// main renamed version 1 after the branch left; the branch never touched it.
	renamed := map[string]map[int]entry{"var Migrations#0": {1: {description: "create the a table"}}}
	if got := compare("f.go", old, renamed, old); len(got) != 0 {
		return fmt.Errorf("a version main changed after the fork was reported: %q", got)
	}
	if got := compare("f.go", old, renamed, map[string]map[int]entry{}); len(got) != 1 {
		return fmt.Errorf("a version absent at the fork point was not reported: %q", got)
	}

	baseLedger := []byte(`{"store_schema_migrations": {"63": {"description": "the reasons", "identity": "aaa"}}}`)
	mainLedger := []byte(`{"store_schema_migrations": {"63": {"description": "the reasons", "identity": "aaa"}, "64": {"description": "holds", "identity": "bbb"}}}`)
	for name, tc := range map[string]struct {
		here string
		want int
	}{
		"a branch behind main":                {string(baseLedger), 0},
		"a branch that took main's version":   {`{"store_schema_migrations": {"63": {"description": "the reasons", "identity": "aaa"}, "64": {"description": "the agent host", "identity": "ccc"}}}`, 1},
		"a branch that edited a shipped one":  {`{"store_schema_migrations": {"63": {"description": "the reasons", "identity": "zzz"}}}`, 1},
		"a branch that dropped a shipped one": {`{}`, 1},
	} {
		got, err := compareLedgers("l.json", []byte(tc.here), mainLedger, baseLedger)
		if err != nil {
			return err
		}
		if len(got) != tc.want {
			return fmt.Errorf("%s: want %d problems, got %q", name, tc.want, got)
		}
	}
	return nil
}
