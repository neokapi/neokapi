package spectest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/format/spec"
	"github.com/neokapi/neokapi/core/formats/plaintext"
)

// expectedFailSpecYAML carries one example per runner path, each tagged
// expected_fail and each disagreeing with the native plaintext reader.
const expectedFailSpecYAML = `format: okf_plaintext
mime_type: text/plain
features:
  - id: extracted
    name: extracted view mismatch
    examples:
      - name: wrong_text
        input_xml: "hello"
        expected_fail: "bridge splits the line differently"
        block_count: 1
        first_block_text: "goodbye"
  - id: invalid
    name: invalid case the reader accepts
    examples:
      - name: accepted
        class: invalid
        input_xml: "plain text reads cleanly"
        expected_fail: "bridge rejects this input"
        expected:
          error: { category: syntax }
`

// childEnv selects the example the re-executed test binary runs.
const childEnv = "SPECTEST_EXPECTED_FAIL_CHILD"

// TestExpectedFailChild is the body the parent re-executes. It does
// nothing in an ordinary run.
func TestExpectedFailChild(t *testing.T) {
	feature := os.Getenv(childEnv)
	if feature == "" {
		t.Skip("runs only when re-executed by TestExpectedFailDoesNotExcuseANativeMismatch")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "spec.yaml")
	if err := os.WriteFile(path, []byte(expectedFailSpecYAML), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	s, err := spec.Load(path)
	if err != nil {
		t.Fatalf("load spec: %v", err)
	}
	var kept []spec.Feature
	for _, f := range s.Features {
		if f.ID == feature {
			kept = append(kept, f)
		}
	}
	s.Features = kept
	r := &NativeRunner{
		Spec:      s,
		NewReader: func(string) format.DataFormatReader { return plaintext.NewReader() },
	}
	r.Run(t)
}

// An expected_fail tag names a difference between native and the bridge,
// which the native runner does not compare. A native mismatch on a tagged
// example must still fail the run.
func TestExpectedFailDoesNotExcuseANativeMismatch(t *testing.T) {
	tests := []struct {
		feature string
		want    string
	}{
		{"extracted", `first_block_text: want "goodbye", got "hello"`},
		{"invalid", "reader accepted malformed input"},
	}
	for _, tc := range tests {
		t.Run(tc.feature, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run", "^TestExpectedFailChild$", "-test.v")
			cmd.Env = append(os.Environ(), childEnv+"="+tc.feature)
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("native mismatch on an expected_fail example passed:\n%s", out)
			}
			if !strings.Contains(string(out), tc.want) {
				t.Fatalf("output does not report %q:\n%s", tc.want, out)
			}
		})
	}
}
