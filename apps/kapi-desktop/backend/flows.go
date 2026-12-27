package backend

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/neokapi/neokapi/core/format"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/host/flowdef"
	"gopkg.in/yaml.v3"
)

// UserFlowInfo is the frontend-facing flow summary.
type UserFlowInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"` // registry.SourceBuiltIn or "user"
	StepCount   int    `json:"step_count"`
	// Steps names each step for the card's chip strip, in order.
	Steps    []string `json:"steps,omitempty"`
	Modified string   `json:"modified,omitempty"`
}

// flowStepLabels names each top-level step for a compact chip strip: the
// step's label if it has one, else the tool it runs. A parallel group is named
// by its own label, else its first branch.
func flowStepLabels(steps []flow.FlowStep) []string {
	labels := make([]string, 0, len(steps))
	for _, s := range steps {
		switch {
		case s.Label != "":
			labels = append(labels, s.Label)
		case s.Tool != "":
			labels = append(labels, s.Tool)
		case len(s.Parallel) > 0:
			if s.Parallel[0].Label != "" {
				labels = append(labels, s.Parallel[0].Label)
			} else if s.Parallel[0].Tool != "" {
				labels = append(labels, s.Parallel[0].Tool)
			}
		}
	}
	return labels
}

// builtInStepLabels names each tool node of a built-in flow, in graph order.
func builtInStepLabels(def flow.FlowDefinition) []string {
	labels := make([]string, 0, len(def.Nodes))
	for _, n := range def.Nodes {
		if n.Type != flow.NodeTool {
			continue
		}
		if n.Label != "" {
			labels = append(labels, n.Label)
		} else {
			labels = append(labels, n.Name)
		}
	}
	return labels
}

// UserFlowDetail is the full flow data for editing.
type UserFlowDetail struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Source      string          `json:"source"`
	Steps       []flow.FlowStep `json:"steps"`
}

// SaveUserFlowRequest is the request to save a user flow.
type SaveUserFlowRequest struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Steps       []flow.FlowStep `json:"steps"`
}

// userFlowFile is the on-disk format for user flows.
type userFlowFile struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Steps       []flow.FlowStep `json:"steps"`
	ModifiedAt  string          `json:"modified_at"`
}

func userFlowsDir() string {
	return namedResourceDir("flows")
}

// ListUserFlows returns built-in + user-saved flows.
func (a *App) ListUserFlows() []UserFlowInfo {
	var result []UserFlowInfo

	// Built-in flows.
	for _, def := range flowdef.BuiltInFlows() {
		stepCount := 0
		for _, n := range def.Nodes {
			if n.Type == flow.NodeTool {
				stepCount++
			}
		}
		result = append(result, UserFlowInfo{
			ID:          def.ID,
			Name:        def.Name,
			Description: def.Description,
			Source:      registry.SourceBuiltIn,
			StepCount:   stepCount,
			Steps:       builtInStepLabels(def),
		})
	}

	// User flows from ~/.config/kapi/flows/.
	dir := userFlowsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return result
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		uf, err := loadUserFlow(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		result = append(result, UserFlowInfo{
			ID:          uf.ID,
			Name:        uf.Name,
			Description: uf.Description,
			Source:      "user",
			StepCount:   len(uf.Steps),
			Steps:       flowStepLabels(uf.Steps),
			Modified:    uf.ModifiedAt,
		})
	}

	slices.SortFunc(result, func(a, b UserFlowInfo) int {
		// Built-in first, then user by modified time.
		if a.Source != b.Source {
			if a.Source == registry.SourceBuiltIn {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.Modified, a.Modified)
	})

	return result
}

// GetUserFlow returns a flow by ID (built-in or user).
func (a *App) GetUserFlow(id string) *UserFlowDetail {
	// Check built-in flows — convert graph to steps manually.
	for _, def := range flowdef.BuiltInFlows() {
		if def.ID == id {
			steps := graphToSteps(&def)
			return &UserFlowDetail{
				ID:          def.ID,
				Name:        def.Name,
				Description: def.Description,
				Source:      registry.SourceBuiltIn,
				Steps:       steps,
			}
		}
	}

	// Check user flows.
	path := filepath.Join(userFlowsDir(), id+".json")
	uf, err := loadUserFlow(path)
	if err != nil {
		return nil
	}
	return &UserFlowDetail{
		ID:          uf.ID,
		Name:        uf.Name,
		Description: uf.Description,
		Source:      "user",
		Steps:       uf.Steps,
	}
}

// SaveUserFlow persists a flow to ~/.config/kapi/flows/.
func (a *App) SaveUserFlow(req SaveUserFlowRequest) error {
	a.actionUsed("edit_flow")
	return saveUserFlow(req)
}

func saveUserFlow(req SaveUserFlowRequest) error {
	dir := userFlowsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create flows directory: %w", err)
	}

	uf := userFlowFile{
		ID:          req.ID,
		Name:        req.Name,
		Description: req.Description,
		Steps:       req.Steps,
		ModifiedAt:  time.Now().Format(time.RFC3339),
	}

	data, err := json.MarshalIndent(uf, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal flow: %w", err)
	}

	path := filepath.Join(dir, req.ID+".json")
	return os.WriteFile(path, data, 0o644)
}

// DeleteUserFlow deletes a user flow. Returns error for built-in flows.
func (a *App) DeleteUserFlow(id string) error {
	a.actionUsed("delete_flow")
	for _, def := range flowdef.BuiltInFlows() {
		if def.ID == id {
			return fmt.Errorf("cannot delete built-in flow %q", id)
		}
	}

	path := filepath.Join(userFlowsDir(), id+".json")
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("delete flow: %w", err)
	}
	return nil
}

// CopyBuiltInFlow creates a user copy of a built-in flow.
func (a *App) CopyBuiltInFlow(builtInID, newName string) (string, error) {
	a.actionUsed("copy_flow")
	detail := a.GetUserFlow(builtInID)
	if detail == nil {
		return "", fmt.Errorf("flow %q not found", builtInID)
	}

	newID := strings.ToLower(strings.ReplaceAll(newName, " ", "-"))
	if err := saveUserFlow(SaveUserFlowRequest{
		ID:          newID,
		Name:        newName,
		Description: detail.Description,
		Steps:       detail.Steps,
	}); err != nil {
		return "", err
	}
	return newID, nil
}

// AdoptFlowResult reports the outcome of adopting a user/built-in flow into a
// project's recipe.
type AdoptFlowResult struct {
	// Name is the key the flow was stored under in the project recipe — the
	// requested name, or a deduped variant ("name-2", "name-3", …) when the
	// requested name already existed.
	Name string `json:"name"`
	// Renamed is true when a collision forced a deduped name.
	Renamed bool `json:"renamed"`
}

// AdoptUserFlowIntoProject copies a user-saved or built-in flow (identified by
// its flow id, as listed by ListUserFlows) into the open project's recipe
// `flows` map and persists the recipe to disk. The flow's steps are translated
// into the recipe's StepsSpec form. If the project already declares a flow with
// the same name, a deduped name ("name-2", …) is used and reported in the
// result; the existing flow is never overwritten.
func (a *App) AdoptUserFlowIntoProject(tabID, flowID string) (*AdoptFlowResult, error) {
	a.actionUsed("add_flow_to_project")
	detail := a.GetUserFlow(flowID)
	if detail == nil {
		return nil, fmt.Errorf("flow %q not found", flowID)
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	op := a.projects[tabID]
	if op == nil {
		return nil, fmt.Errorf("tab %q not found", tabID)
	}
	if op.Project == nil {
		return nil, fmt.Errorf("tab %q has no project loaded", tabID)
	}
	if op.Project.Flows == nil {
		op.Project.Flows = make(map[string]*flow.StepsSpec)
	}

	name, renamed := dedupeFlowName(detail.Name, op.Project.Flows)
	op.Project.Flows[name] = &flow.StepsSpec{Steps: detail.Steps}

	if op.Path == "" {
		return nil, errors.New("project has no file path; save it before adopting flows")
	}
	if err := a.saveRecipe(op); err != nil {
		// Roll back the in-memory addition so state stays consistent with disk.
		delete(op.Project.Flows, name)
		return nil, fmt.Errorf("save project: %w", err)
	}

	return &AdoptFlowResult{Name: name, Renamed: renamed}, nil
}

// dedupeFlowName returns a flow name that does not collide with existing keys.
// An empty requested name defaults to "flow". On collision it appends "-2",
// "-3", … until a free name is found.
func dedupeFlowName(requested string, existing map[string]*flow.StepsSpec) (string, bool) {
	base := strings.TrimSpace(requested)
	if base == "" {
		base = "flow"
	}
	if _, taken := existing[base]; !taken {
		return base, false
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s-%d", base, i)
		if _, taken := existing[candidate]; !taken {
			return candidate, true
		}
	}
}

// OpenFlowFileDialog shows a native file dialog to open a flow YAML file.
func (a *App) OpenFlowFileDialog() (*UserFlowDetail, error) {
	a.actionUsed("import_flow")
	if a.app == nil {
		return nil, nil
	}
	path, err := a.app.Dialog.OpenFile().
		AddFilter("Flow Files", "*.yaml;*.yml;*.json").
		AddFilter("All Files", "*").
		PromptForSingleSelection()
	if err != nil {
		return nil, err
	}
	if path == "" {
		return nil, nil
	}
	return a.openFlowFile(path)
}

func (a *App) openFlowFile(path string) (*UserFlowDetail, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read flow file: %w", err)
	}

	// Try JSON first.
	var uf userFlowFile
	if err := json.Unmarshal(data, &uf); err == nil && len(uf.Steps) > 0 {
		return &UserFlowDetail{
			ID:          uf.ID,
			Name:        uf.Name,
			Description: uf.Description,
			Source:      "file",
			Steps:       uf.Steps,
		}, nil
	}

	// Try YAML (StepsSpec format).
	var spec flow.StepsSpec
	if err := yaml.Unmarshal(data, &spec); err == nil && len(spec.Steps) > 0 {
		name := filepath.Base(path)
		name = format.TrimExt(name)
		return &UserFlowDetail{
			ID:     name,
			Name:   name,
			Source: "file",
			Steps:  spec.Steps,
		}, nil
	}

	return nil, fmt.Errorf("could not parse %q as a flow file", path)
}

// SaveFlowFileDialog shows a native save dialog and writes a flow as YAML.
func (a *App) SaveFlowFileDialog(name string, steps []flow.FlowStep) error {
	a.actionUsed("export_flow")
	if a.app == nil {
		return nil
	}
	path, err := a.app.Dialog.SaveFile().
		AddFilter("YAML Files", "*.yaml").
		AddFilter("JSON Files", "*.json").
		SetFilename(name + ".yaml").
		PromptForSingleSelection()
	if err != nil {
		return err
	}
	if path == "" {
		return nil
	}

	spec := flow.StepsSpec{Steps: steps}

	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".json" {
		data, err := json.MarshalIndent(spec, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal flow: %w", err)
		}
		return os.WriteFile(path, data, 0o644)
	}

	// Default to YAML.
	if ext != ".yaml" && ext != ".yml" {
		path += ".yaml"
	}
	data, err := yaml.Marshal(spec)
	if err != nil {
		return fmt.Errorf("marshal flow: %w", err)
	}
	return os.WriteFile(path, data, 0o644)
}

// graphToSteps extracts tool steps from a FlowDefinition in topological order.
func graphToSteps(def *flow.FlowDefinition) []flow.FlowStep {
	// Sort tool nodes by X position (left to right).
	type toolNode struct {
		name   string
		label  string
		config map[string]any
		x      float64
	}
	var tools []toolNode
	for _, n := range def.Nodes {
		if n.Type == flow.NodeTool {
			tools = append(tools, toolNode{
				name:   n.Name,
				label:  n.Label,
				config: n.Config,
				x:      n.Position.X,
			})
		}
	}
	slices.SortFunc(tools, func(a, b toolNode) int { return cmp.Compare(a.x, b.x) })

	steps := make([]flow.FlowStep, len(tools))
	for i, t := range tools {
		steps[i] = flow.FlowStep{
			Tool:   t.name,
			Label:  t.label,
			Config: t.config,
		}
	}
	return steps
}

func loadUserFlow(path string) (*userFlowFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var uf userFlowFile
	if err := json.Unmarshal(data, &uf); err != nil {
		return nil, err
	}
	return &uf, nil
}
