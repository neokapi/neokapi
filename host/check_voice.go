package host

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/host/pluginhost"
)

// The voice-similarity check drives the out-of-process kapi-check plugin, which
// runs a small multilingual sentence-embedding ONNX model in-process and speaks
// a line-delimited JSON protocol on stdin/stdout. The model and its native
// stack live only in the plugin; the host knows the wire protocol but does not
// import the plugin module, so the CLI stays free of the heavy build.
//
// It is a proxy, not a verdict: low cosine similarity to a profile's on-voice
// examples is reported as a MINOR, advisory finding ("reads off-voice"), never
// a hard gate.

const checkPluginName = "check"

// voiceCheckRequest / voiceCheckResponse mirror the kapi-check protocol
// (checkproto-line-json-v1, see plugins/check/checkproto). Duplicated
// intentionally so the CLI does not depend on the plugin module.
type voiceCheckRequest struct {
	ID    int64    `json:"id,omitempty"`
	Op    string   `json:"op"`
	Text  string   `json:"text,omitempty"`
	Refs  []string `json:"refs,omitempty"`
	Texts []string `json:"texts,omitempty"`
	Model string   `json:"model,omitempty"`
}

type voiceCheckResponse struct {
	ID     int64                 `json:"id,omitempty"`
	Scores []float64             `json:"scores,omitempty"`
	Parses [][]check.GrammarWord `json:"parses,omitempty"`
	Error  string                `json:"error,omitempty"`
}

// voiceTransport is the kapi-check similarity round trip, abstracted so the
// check logic is testable without spawning a subprocess.
type voiceTransport interface {
	similarity(text string, refs []string) ([]float64, error)
}

// DefaultVoiceSimilarity is the cosine cutoff below which a block's source text
// is flagged as reading off-voice relative to its closest profile example.
const DefaultVoiceSimilarity = 0.80

// voiceExamples returns the on-voice reference texts from a profile (its
// examples' "after" strings, the desired voice). Empty when the profile has no
// examples, in which case the voice check has nothing to compare against.
func voiceExamples(p *profile.VoiceProfile) []string {
	if p == nil {
		return nil
	}
	refs := make([]string, 0, len(p.Examples))
	for _, ex := range p.Examples {
		if ex.After != "" {
			refs = append(refs, ex.After)
		}
	}
	return refs
}

// voiceSimilarityFindings flags blocks whose source reads off-voice: it asks the
// transport for the cosine similarity of each block to the on-voice references
// and, when the best match is below threshold, emits a minor advisory finding.
func voiceSimilarityFindings(blocks []*model.Block, refs []string, t voiceTransport, threshold float64) ([]check.Finding, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	if threshold <= 0 {
		threshold = DefaultVoiceSimilarity
	}
	var findings []check.Finding
	for _, b := range blocks {
		text := b.SourceText()
		if text == "" {
			continue
		}
		scores, err := t.similarity(text, refs)
		if err != nil {
			return nil, err
		}
		best := 0.0
		for _, s := range scores {
			if s > best {
				best = s
			}
		}
		if best < threshold {
			findings = append(findings, check.Finding{
				Category:     "voice",
				Message:      fmt.Sprintf("Reads off-voice: closest brand example similarity %.2f (below %.2f)", best, threshold),
				Suggestion:   "Rephrase toward the voice profile examples, or widen the examples if this is acceptable",
				OriginalText: text,
				Metadata:     map[string]string{"similarity": fmt.Sprintf("%.3f", best)},
			})
		}
	}
	return findings, nil
}

// dialVoicePlugin discovers and starts the kapi-check plugin, returning a
// transport and the version the plugin's manifest declares, which the
// evaluation record names as the analyzer's provider. It fails closed with
// guidance when the plugin is not installed, downloading nothing on its own;
// the deterministic checks still ran.
func dialVoicePlugin(ctx context.Context) (voiceTransport, func(), string, error) {
	plugin := findCheckPlugin()
	if plugin == nil {
		return nil, nil, "", fmt.Errorf(
			"voice check requires the %q plugin; install it with `kapi plugins install check` "+
				"(then `kapi models pull check` downloads the model), or skip it by omitting --voice",
			checkPluginName)
	}
	proc, err := startCheckPlugin(ctx, plugin)
	if err != nil {
		return nil, nil, "", err
	}
	return proc, proc.close, plugin.Version(), nil
}

// findCheckPlugin returns the installed kapi-check plugin, or nil.
func findCheckPlugin() *pluginhost.Plugin {
	for _, p := range pluginhost.Discover(pluginhost.DiscoverOptions{
		EnvPluginsDir: os.Getenv("KAPI_PLUGINS_DIR"),
	}) {
		if p.Name() == checkPluginName {
			return p
		}
	}
	return nil
}

// startCheckPlugin starts the kapi-check plugin.
func startCheckPlugin(ctx context.Context, p *pluginhost.Plugin) (*checkProcess, error) {
	if err := pluginhost.CheckLaunch(p); err != nil {
		return nil, err
	}
	return startCheckProcess(ctx, p.BinaryPath)
}

// checkProcess is the live kapi-check subprocess and its transport.
type checkProcess struct {
	cmd *exec.Cmd
	mu  sync.Mutex
	enc *json.Encoder
	sc  *bufio.Scanner
	id  int64
}

func startCheckProcess(ctx context.Context, bin string) (*checkProcess, error) {
	cmd := exec.CommandContext(ctx, bin, "serve")
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("check plugin stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("check plugin stdout: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start check plugin %q: %w", bin, err)
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	return &checkProcess{cmd: cmd, enc: json.NewEncoder(stdin), sc: sc}, nil
}

func (s *checkProcess) similarity(text string, refs []string) ([]float64, error) {
	resp, err := s.roundTrip(voiceCheckRequest{Op: "similarity", Text: text, Refs: refs})
	return resp.Scores, err
}

func (s *checkProcess) parse(texts []string, model string) ([][]check.GrammarWord, error) {
	resp, err := s.roundTrip(voiceCheckRequest{Op: "parse", Texts: texts, Model: model})
	return resp.Parses, err
}

func (s *checkProcess) roundTrip(req voiceCheckRequest) (voiceCheckResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.id++
	req.ID = s.id
	var resp voiceCheckResponse
	if err := s.enc.Encode(req); err != nil {
		return resp, fmt.Errorf("write request: %w", err)
	}
	if !s.sc.Scan() {
		if err := s.sc.Err(); err != nil {
			return resp, fmt.Errorf("read response: %w", err)
		}
		return resp, fmt.Errorf("the kapi-check plugin stopped before it returned a result: %w", io.ErrUnexpectedEOF)
	}
	if err := json.Unmarshal(s.sc.Bytes(), &resp); err != nil {
		return resp, fmt.Errorf("decode response: %w", err)
	}
	if resp.Error != "" {
		return resp, errors.New(resp.Error)
	}
	return resp, nil
}

func (s *checkProcess) close() {
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
		_ = s.cmd.Wait()
	}
}
