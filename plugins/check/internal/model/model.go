// Package model maps the kapi-check sentence-embedding model files to their
// on-disk paths.
//
// The plugin no longer downloads anything: model acquisition is owned by the
// HOST (kapi). The model is declared in the plugin manifest and fetched +
// verified + cached by `kapi models pull check` (cli.EnsureModel), replacing
// the old bespoke `kapi-check pull`. This package resolves the staged files; its
// cache root mirrors the host's convention ($XDG_CACHE_HOME/kapi/models/check)
// so the plugin finds exactly what the host staged, and honors
// $KAPI_CHECK_MODELS_ROOT when a host provider sets it.
//
// Pure Go (os + path); builds and unit-tests without the ONNX runtime or
// tokenizer native libraries present.
package model

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

const (
	onnxFile      = "model.onnx"
	tokenizerFile = "tokenizer.json"
)

// Spec identifies one checker model and the cache version it is staged under.
// The host manifest's `models` section is the source of truth for what to
// download (URLs + pinned digests); this registry maps a model name to its cache
// version + embedding dimension and must stay in lockstep with the manifest.
type Spec struct {
	// Name is the model id (e.g. "e5-small-int8") and the cache key.
	Name string
	// Version must match the manifest model asset's version.
	Version string
	// Dim is the embedding dimension (for sanity checks / info). It is 0 for a
	// model that parses.
	Dim int
	// Files are the files that the model needs. Unset, they are the ONNX file
	// and the tokenizer of an embedding model.
	Files []string
	// Default marks the model used when none is named.
	Default bool
}

// Registry is the set of models the plugin supports. Keep id + version in
// lockstep with plugins/check/manifest.json `models`.
var Registry = []Spec{
	{Name: "e5-small-int8", Version: "1", Dim: 384, Default: true},
	{Name: "kniv-v8-small-en", Version: "1", Files: []string{
		"plain-q8e.onnx", "plain-q8e.onnx.data", "dep_rel-int8.onnx", "onnx_meta.json", tokenizerFile,
	}},
}

// DefaultModelName returns the registry's default model name.
func DefaultModelName() string {
	for _, s := range Registry {
		if s.Default {
			return s.Name
		}
	}
	if len(Registry) > 0 {
		return Registry[0].Name
	}
	return ""
}

// Lookup returns the Spec for the named model, or false if unknown. An empty
// name resolves to the default model.
func Lookup(name string) (Spec, bool) {
	if name == "" {
		name = DefaultModelName()
	}
	for _, s := range Registry {
		if s.Name == name {
			return s, true
		}
	}
	return Spec{}, false
}

// Paths holds the resolved on-disk locations of a model's files.
type Paths struct {
	Dir       string
	ONNX      string
	Tokenizer string
	Dim       int
}

// ModelsRoot returns the plugin's model-cache root, mirroring the host's
// $XDG_CACHE_HOME/kapi/models/check convention so the plugin resolves exactly
// what `kapi models pull check` stages. Precedence: $KAPI_CHECK_MODELS_ROOT (set
// by a host provider, if any), then $KAPI_MODELS_CACHE/check, then
// $XDG_CACHE_HOME/kapi/models/check, then ~/.cache/kapi/models/check.
func ModelsRoot() (string, error) {
	if v := os.Getenv("KAPI_CHECK_MODELS_ROOT"); v != "" {
		return v, nil
	}
	if v := os.Getenv("KAPI_MODELS_CACHE"); v != "" {
		return filepath.Join(v, "check"), nil
	}
	if v := os.Getenv("XDG_CACHE_HOME"); v != "" {
		return filepath.Join(v, "kapi", "models", "check"), nil
	}
	if testing.Testing() {
		// A test binary keeps off the developer's cache (core/dataroot), in a
		// private directory of its own that no other user can name in advance.
		dir, err := testModelsDir()
		if err != nil {
			return "", fmt.Errorf("model: test cache root: %w", err)
		}
		return filepath.Join(dir, "check"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("model: resolve cache root: %w", err)
	}
	return filepath.Join(home, ".cache", "kapi", "models", "check"), nil
}

// ResolveInDir maps the named model's files to their on-disk paths within root
// (<root>/<id>/<version>/), where the host has staged + verified them. It does
// no network access: a missing model must be (re)provisioned via the host
// (`kapi models pull check`).
func ResolveInDir(name, root string) (Paths, error) {
	dir, err := Dir(name, root)
	if err != nil {
		return Paths{}, err
	}
	spec, _ := Lookup(name)
	return Paths{
		Dir:       dir,
		ONNX:      filepath.Join(dir, onnxFile),
		Tokenizer: filepath.Join(dir, tokenizerFile),
		Dim:       spec.Dim,
	}, nil
}

// Dir returns the directory of the named model within root, with every file of
// the model in it.
func Dir(name, root string) (string, error) {
	spec, ok := Lookup(name)
	if !ok {
		return "", fmt.Errorf("model: unknown model %q", name)
	}
	if root == "" {
		return "", fmt.Errorf("model: no model root provided (run `%s`)", spec.PullCommand())
	}
	files := spec.Files
	if len(files) == 0 {
		files = []string{onnxFile, tokenizerFile}
	}
	dir := filepath.Join(root, spec.Name, spec.Version)
	for _, f := range files {
		if fi, err := os.Stat(filepath.Join(dir, f)); err != nil || fi.Size() == 0 {
			return "", fmt.Errorf("model: %s: missing or empty %q in %s "+
				"(run `%s` to (re)stage it)", spec.Name, f, dir, spec.PullCommand())
		}
	}
	return dir, nil
}

// PullCommand is the command that downloads the model.
func (s Spec) PullCommand() string {
	if s.Default {
		return "kapi models pull check"
	}
	return "kapi models pull check/" + s.Name
}

// Present reports whether the named model is fully staged in the cache.
func Present(name string) bool {
	root, err := ModelsRoot()
	if err != nil {
		return false
	}
	_, err = Dir(name, root)
	return err == nil
}

// testModels is the test binary's model cache root, made on first use by
// os.MkdirTemp (mode 0700, a name no other user can predict) and removed by
// removeTestModelsDir from the package's TestMain.
var testModels struct {
	sync.Mutex
	dir string
}

func testModelsDir() (string, error) {
	testModels.Lock()
	defer testModels.Unlock()
	if testModels.dir == "" {
		dir, err := os.MkdirTemp("", "kapi-test-models-")
		if err != nil {
			return "", err
		}
		testModels.dir = dir
	}
	return testModels.dir, nil
}

// removeTestModelsDir removes the test model cache root, if a test made one.
func removeTestModelsDir() {
	testModels.Lock()
	defer testModels.Unlock()
	if testModels.dir != "" {
		_ = os.RemoveAll(testModels.dir)
		testModels.dir = ""
	}
}
