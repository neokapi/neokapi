// Command thirdparty writes the license texts of the libraries a Go binary is
// built from, for the copy that travels with a download. Apache-2.0, MIT and
// BSD licenses all ask for that copy.
//
// The libraries are the modules `go list -deps` names for the package, the
// build tags and the platform, so the file holds what the linker was given and
// nothing else. Of each module it takes the license and notice files in the
// module's root, and in the directories between the root and a linked package,
// where a package adapted from another project keeps that project's license. A
// module without any fails the run, unless the directory -added names holds the
// text its authors published elsewhere.
//
// Go's own license is read from the toolchain. The C libraries linked into a
// binary have theirs in packaging/licenses, and -text names them.
//
//	go run ./scripts/thirdparty -C kapi -tags fts5 -goos windows -goarch amd64 \
//	  -added packaging/licenses/modules -text "ICU=packaging/licenses/ICU.txt" \
//	  -binary out/kapi.exe -o out/THIRD_PARTY_LICENSES.txt ./cmd/kapi
//
// scripts/binary-licenses.sh is the one caller.
//
// With -binary it also reads the modules recorded in the finished binary and
// fails when one of them is missing from the file.
package main

import (
	"bytes"
	"cmp"
	"context"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

// ownModules is the path every module of this repository starts with. Their
// license is the LICENSE beside the file this command writes.
const ownModules = "github.com/neokapi/neokapi"

// licenseFile matches the names projects give a license or notice, and not the
// source files that are named after one.
var licenseFile = regexp.MustCompile(`(?i)^(un)?(licen[cs]e|copying|copyright|notice|patents)([-_.][a-z0-9._-]*)?$`)

var sourceFile = regexp.MustCompile(`(?i)\.(go|py|js|ts|sh|ya?ml|json|tmpl|html)$`)

// component is one library with its license texts.
type component struct {
	name, version string
	texts         []licenseText
}

type licenseText struct{ name, body string }

type listed struct {
	Dir    string
	Module *struct {
		Path, Version, Dir string
		Main               bool
		Replace            *struct{ Path, Version, Dir string }
	}
}

type options struct {
	dir, tags, goos, goarch, added, binary, out string
	own, texts                                  []string
	packages                                    []string
}

func main() {
	var o options
	flag.StringVar(&o.dir, "C", ".", "directory of the module that holds the packages")
	flag.StringVar(&o.tags, "tags", "", "build tags, comma-separated, as the build passes them")
	flag.StringVar(&o.goos, "goos", runtime.GOOS, "platform the binary is built for")
	flag.StringVar(&o.goarch, "goarch", runtime.GOARCH, "architecture the binary is built for")
	flag.StringVar(&o.added, "added", "", "directory with a license for each module that ships none, by module path")
	flag.StringVar(&o.binary, "binary", "", "finished binary whose modules must all be in the file")
	flag.StringVar(&o.out, "o", "", "file to write")
	named := func(to *[]string) func(string) error {
		return func(v string) error {
			if name, file, ok := strings.Cut(v, "="); !ok || name == "" || file == "" {
				return errors.New("want NAME=FILE")
			}
			*to = append(*to, v)
			return nil
		}
	}
	flag.Func("own", "NAME=FILE, the license of the program itself, for a file that is shown on its own", named(&o.own))
	flag.Func("text", "NAME=FILE, a license text that no Go module carries (repeatable)", named(&o.texts))
	flag.Parse()
	o.packages = flag.Args()
	if o.out == "" || len(o.packages) == 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(context.Background(), o); err != nil {
		fmt.Fprintln(os.Stderr, "thirdparty:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, o options) error {
	packages, err := list(ctx, o)
	if err != nil {
		return err
	}
	components, err := collect(packages, o.added)
	if err != nil {
		return err
	}
	if o.binary != "" {
		if err := holds(components, o.binary); err != nil {
			return err
		}
	}
	first, err := toolchain(ctx)
	if err != nil {
		return err
	}
	texts, err := read(o.texts)
	if err != nil {
		return err
	}
	program, err := read(o.own)
	if err != nil {
		return err
	}
	extra := append([]component{first}, texts...)
	var b bytes.Buffer
	write(&b, program, append(extra, components...))
	if err := os.MkdirAll(filepath.Dir(o.out), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(o.out, b.Bytes(), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "thirdparty: %s holds the licenses of %d libraries\n", o.out, len(extra)+len(components))
	return nil
}

// read takes the texts a caller names as NAME=FILE.
func read(named []string) ([]component, error) {
	var out []component
	for _, v := range named {
		name, file, _ := strings.Cut(v, "=")
		body, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		out = append(out, component{name: name, texts: []licenseText{{filepath.Base(file), string(body)}}})
	}
	return out, nil
}

// list asks Go for every package the build links.
func list(ctx context.Context, o options) ([]listed, error) {
	cmd := exec.CommandContext(ctx, "go", append([]string{"list", "-deps", "-tags", o.tags, "-json=Dir,Module"}, o.packages...)...)
	cmd.Dir = o.dir
	cmd.Env = append(os.Environ(), "GOOS="+o.goos, "GOARCH="+o.goarch, "CGO_ENABLED=1")
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %w", err)
	}
	var all []listed
	for dec := json.NewDecoder(bytes.NewReader(out)); ; {
		var p listed
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			return all, nil
		} else if err != nil {
			return nil, fmt.Errorf("go list: %w", err)
		}
		all = append(all, p)
	}
}

// collect reads the license texts of the modules packages belong to, sorted by
// module path. Packages of the standard library and of this repository are left
// out.
func collect(packages []listed, added string) ([]component, error) {
	type module struct {
		version, dir string
		dirs         map[string]bool
	}
	modules := map[string]*module{}
	for _, p := range packages {
		if p.Module == nil || p.Module.Main || own(p.Module.Path) {
			continue
		}
		m := modules[p.Module.Path]
		if m == nil {
			m = &module{version: p.Module.Version, dir: p.Module.Dir, dirs: map[string]bool{}}
			if r := p.Module.Replace; r != nil {
				m.version, m.dir = cmp.Or(r.Version, m.version), cmp.Or(r.Dir, m.dir)
			}
			modules[p.Module.Path] = m
		}
		for d := p.Dir; len(d) >= len(m.dir) && strings.HasPrefix(d, m.dir); d = filepath.Dir(d) {
			m.dirs[d] = true
			if d == m.dir {
				break
			}
		}
	}
	var out []component
	var without []string
	for path, m := range modules {
		c := component{name: path, version: m.version}
		for _, dir := range sorted(m.dirs) {
			texts, err := textsIn(m.dir, dir)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			c.texts = append(c.texts, texts...)
		}
		if len(c.texts) == 0 && added != "" {
			dir := filepath.Join(added, filepath.FromSlash(path))
			texts, err := textsIn(dir, dir)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			c.texts = texts
		}
		if len(c.texts) == 0 {
			without = append(without, path+" "+m.version)
			continue
		}
		out = append(out, c)
	}
	if len(without) > 0 {
		slices.Sort(without)
		return nil, fmt.Errorf("no license text in:\n  %s", strings.Join(without, "\n  "))
	}
	slices.SortFunc(out, func(a, b component) int { return cmp.Compare(a.name, b.name) })
	return out, nil
}

// textsIn reads the license files of one directory of the module at root.
func textsIn(root, dir string) ([]licenseText, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []licenseText
	for _, e := range entries {
		if !e.Type().IsRegular() || !licenseFile.MatchString(e.Name()) || sourceFile.MatchString(e.Name()) {
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		name, err := filepath.Rel(root, filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		out = append(out, licenseText{filepath.ToSlash(name), string(body)})
	}
	return out, nil
}

// toolchain is the license of Go itself, whose runtime and standard library are
// in every binary. A packaged Go can keep it one directory above GOROOT.
func toolchain(ctx context.Context) (component, error) {
	out, err := exec.CommandContext(ctx, "go", "env", "GOROOT", "GOVERSION").Output()
	if err != nil {
		return component{}, fmt.Errorf("go env: %w", err)
	}
	lines := strings.Split(strings.ReplaceAll(strings.TrimSpace(string(out)), "\r", ""), "\n")
	if len(lines) != 2 {
		return component{}, fmt.Errorf("go env: unexpected answer %q", out)
	}
	c := component{name: "The Go programming language", version: strings.TrimPrefix(lines[1], "go")}
	for _, dir := range []string{lines[0], filepath.Dir(lines[0])} {
		body, err := os.ReadFile(filepath.Join(dir, "LICENSE"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return component{}, err
		}
		c.texts = []licenseText{{"LICENSE", string(body)}}
		return c, nil
	}
	return component{}, fmt.Errorf("no LICENSE in or above %s", lines[0])
}

// holds fails when binary records a module that components leaves out.
func holds(components []component, binary string) error {
	info, err := buildinfo.ReadFile(binary)
	if err != nil {
		return fmt.Errorf("%s: %w", binary, err)
	}
	known := map[string]string{}
	for _, c := range components {
		known[c.name] = c.version
	}
	var missing []string
	for _, d := range info.Deps {
		if own(d.Path) {
			continue
		}
		version := d.Version
		if d.Replace != nil {
			version = cmp.Or(d.Replace.Version, version)
		}
		if v, ok := known[d.Path]; !ok || v != version {
			missing = append(missing, d.Path+" "+version)
		}
	}
	if len(info.Deps) == 0 {
		return fmt.Errorf("%s records no modules", binary)
	}
	if len(missing) > 0 {
		return fmt.Errorf("%s is built from libraries whose license is not listed:\n  %s", binary, strings.Join(missing, "\n  "))
	}
	return nil
}

func own(path string) bool { return path == ownModules || strings.HasPrefix(path, ownModules+"/") }

func sorted(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

const rule = "================================================================================"

// write prints the license of the program itself, when the caller names one,
// and every component with its texts. Line ends are LF whatever the source had,
// so the file reads the same on each platform.
func write(w *bytes.Buffer, program, components []component) {
	where := "in LICENSE"
	for _, c := range program {
		where = "above"
		for _, t := range c.texts {
			fmt.Fprintf(w, "%s\n\n%s\n\n%s\n", c.name, plain(t.body), rule)
		}
	}
	fmt.Fprintln(w, "Licenses of the third-party software in this program")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "The program is built from the libraries below. Each is followed by the license")
	fmt.Fprintf(w, "and notice texts it comes with. The license of the program itself is %s.\n", where)
	fmt.Fprintln(w)
	for _, c := range components {
		fmt.Fprintf(w, "  %s\n", strings.TrimSpace(c.name+" "+c.version))
	}
	for _, c := range components {
		fmt.Fprintf(w, "\n%s\n%s\n%s\n", rule, strings.TrimSpace(c.name+" "+c.version), rule)
		for _, t := range c.texts {
			fmt.Fprintf(w, "\n--- %s\n\n%s\n", t.name, plain(t.body))
		}
	}
}

func plain(body string) string {
	body = strings.ReplaceAll(strings.ToValidUTF8(body, "\uFFFD"), "\r\n", "\n")
	return strings.TrimRight(strings.TrimPrefix(body, "\uFEFF"), "\n ")
}
