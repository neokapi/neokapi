// Package mcptools is the kapi binary's MCP porcelain: the file-shaped tools
// (format detection, the flow verbs, the review verbs) that sit alongside the
// host's own MCP tools on the `kapi mcp` server. Registration happens in
// init(), so importing the package is what exposes the tools.
//
// It is a library rather than part of `package main` so the tool surface can be
// enumerated without running the binary. The reference generator and the
// surface snapshot both link it directly.
package mcptools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/core/change/filehome"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/host"
)

func init() {
	cli.RegisterMCPToolFactory(registerKapiTools)
}

// registerKapiTools registers all kapi MCP tools on the given server.
func registerKapiTools(server *mcp.Server, a *cli.App) {
	// The arguments that name a location, which the roots middleware checks
	// (host/mcp_args.go).
	host.DeclareMCPPathArgs("detect_format", host.MCPArgPath, "path")
	host.DeclareMCPPathArgs("run_flow", host.MCPArgPath, "path", "output_path")
	host.DeclareMCPPathArgs("pseudo_translate", host.MCPArgPath, "path", "output_path")
	// Outside a project a call writes under the directory the server was
	// started in and the roots its client declares (writescope.go).
	startDir, _ := os.Getwd()
	if a.MCPSurface.AllTools {
		mcp.AddTool(server, &mcp.Tool{
			Name:        "list_formats",
			Description: "List all supported file formats with their extensions, MIME types, and read/write capabilities",
		}, func(ctx context.Context, req *mcp.CallToolRequest, input struct{}) (*mcp.CallToolResult, ListFormatsOutput, error) {
			return handleListFormats(a)
		})
	}

	mcp.AddTool(server, &mcp.Tool{
		Name:        "detect_format",
		Description: "Detect the file format from a file path based on its extension",
	}, func(ctx context.Context, req *mcp.CallToolRequest, input DetectFormatInput) (*mcp.CallToolResult, DetectFormatOutput, error) {
		return handleDetectFormat(a, input)
	})

	if a.MCPSurface.AllFlows {
		mcp.AddTool(server, &mcp.Tool{
			Name:        "run_flow",
			Description: "Execute a processing flow (e.g. pseudo-translate, qa) on a file",
		}, func(ctx context.Context, req *mcp.CallToolRequest, input RunFlowInput) (*mcp.CallToolResult, RunFlowOutput, error) {
			return handleRunFlow(withWriteRoots(ctx, sessionWriteRoots(ctx, req, startDir)), a, input)
		})
	}

	if a.MCPSurface.AllFlows {
		mcp.AddTool(server, &mcp.Tool{
			Name:        "list_flows",
			Description: "List the processing flows run_flow can run: the project's own (inline in its kapi.yaml, then its flows_dir files), then kapi's built-in flows, each name once",
		}, func(ctx context.Context, req *mcp.CallToolRequest, input ListFlowsInput) (*mcp.CallToolResult, ListFlowsOutput, error) {
			return handleListFlows(ctx, a, input)
		})
	}

	if a.MCPSurface.AllTools {
		mcp.AddTool(server, &mcp.Tool{
			Name:        "list_tools",
			Description: "List all available processing tools",
		}, func(ctx context.Context, req *mcp.CallToolRequest, input struct{}) (*mcp.CallToolResult, ListToolsOutput, error) {
			return handleListTools(a)
		})
	}

	if a.MCPSurface.AllTools {
		mcp.AddTool(server, &mcp.Tool{
			Name:        "pseudo_translate",
			Description: "Pseudo-translate a file to test whether the UI has room for expanded text",
		}, func(ctx context.Context, req *mcp.CallToolRequest, input PseudoTranslateInput) (*mcp.CallToolResult, RunFlowOutput, error) {
			return handlePseudoTranslate(withWriteRoots(ctx, sessionWriteRoots(ctx, req, startDir)), a, input)
		})
	}
}

// --- Input/Output types ---

type DetectFormatInput struct {
	Path string `json:"path" jsonschema:"File path to detect format from"`
}

type DetectFormatOutput struct {
	Format     string   `json:"format"`
	Extensions []string `json:"extensions,omitempty"`
	HasReader  bool     `json:"has_reader"`
	HasWriter  bool     `json:"has_writer"`
}

type RunFlowInput struct {
	FlowName   string `json:"flow_name" jsonschema:"Name of the flow to run (e.g. pseudo-translate or qa)"`
	Path       string `json:"path,omitempty" jsonschema:"Input file path (optional when project has content patterns)"`
	Project    string `json:"project,omitempty" jsonschema:"the project this call acts on: its kapi.yaml, its root directory, or any path inside it (default: the project the MCP server started in); the flow runs scoped to it"`
	SourceLang string `json:"source_lang,omitempty" jsonschema:"Source language (default: en)"`
	TargetLang string `json:"target_lang,omitempty" jsonschema:"Target language"`
	OutputPath string `json:"output_path,omitempty" jsonschema:"Output file path (default: auto-generated)"`
}

type RunFlowOutput struct {
	FlowName   string `json:"flow_name"`
	InputPath  string `json:"input_path"`
	OutputPath string `json:"output_path"`
}

type PseudoTranslateInput struct {
	Path       string `json:"path" jsonschema:"File path to pseudo-translate"`
	TargetLang string `json:"target_lang,omitempty" jsonschema:"Target language (default: qps)"`
	OutputPath string `json:"output_path,omitempty" jsonschema:"Output file path (default: auto-generated)"`
}

type FormatEntry struct {
	Name        string   `json:"name"`
	DisplayName string   `json:"display_name,omitempty"`
	Extensions  []string `json:"extensions,omitempty"`
	MimeTypes   []string `json:"mime_types,omitempty"`
	HasReader   bool     `json:"has_reader"`
	HasWriter   bool     `json:"has_writer"`
	Source      string   `json:"source"`
}

type ListFormatsOutput struct {
	Formats []FormatEntry `json:"formats"`
	Total   int           `json:"total"`
}

type ListFlowsInput struct {
	Project string `json:"project,omitempty" jsonschema:"the project this call acts on: its kapi.yaml, its root directory, or any path inside it (default: the project the MCP server started in); its own flows are listed"`
}

type FlowEntry struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Source is where run_flow resolves the name: inline (the recipe's
	// flows:), file (its flows_dir:) or builtin.
	Source string `json:"source"`
	// Path is the file the flow is declared in, for a project flow.
	Path  string `json:"path,omitempty"`
	Steps int    `json:"steps,omitempty"`
}

type ListFlowsOutput struct {
	Flows []FlowEntry `json:"flows"`
	Total int         `json:"total"`
	// Warning says why the project's own flows are missing, when its recipe
	// does not load.
	Warning string `json:"warning,omitempty"`
}

type ToolEntry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
}

type ListToolsOutput struct {
	Tools []ToolEntry `json:"tools"`
	Total int         `json:"total"`
}

// --- Handlers ---

func handleListFormats(a *cli.App) (*mcp.CallToolResult, ListFormatsOutput, error) {
	infos := a.FormatReg.FormatInfos()
	entries := make([]FormatEntry, len(infos))
	for i, info := range infos {
		entries[i] = FormatEntry{
			Name:        string(info.Name),
			DisplayName: info.DisplayName,
			Extensions:  info.Extensions,
			MimeTypes:   info.MimeTypes,
			HasReader:   info.HasReader,
			HasWriter:   info.HasWriter,
			Source:      info.Source,
		}
	}
	return nil, ListFormatsOutput{Formats: entries, Total: len(entries)}, nil
}

func handleDetectFormat(a *cli.App, input DetectFormatInput) (*mcp.CallToolResult, DetectFormatOutput, error) {
	ext := filepath.Ext(input.Path)
	if ext == "" {
		return nil, DetectFormatOutput{}, fmt.Errorf("no file extension in path %q", input.Path)
	}

	fmtName, err := a.FormatReg.Detect(input.Path, registry.DetectOptions{ExtensionOnly: true})
	if err != nil {
		return nil, DetectFormatOutput{}, fmt.Errorf("unable to detect format: %w", err)
	}

	out := DetectFormatOutput{Format: string(fmtName)}
	if info := a.FormatReg.FormatInfo(fmtName); info != nil {
		out.Extensions = info.Extensions
		out.HasReader = info.HasReader
		out.HasWriter = info.HasWriter
	}
	return nil, out, nil
}

func handleRunFlow(ctx context.Context, a *cli.App, input RunFlowInput) (*mcp.CallToolResult, RunFlowOutput, error) {
	// With a project in scope, ProjectContext supplies the defaults and the
	// content resolution.
	projectPath, err := a.ResolveMCPCallProject(ctx, input.Project)
	if err != nil {
		return nil, RunFlowOutput{}, err
	}
	if projectPath != "" {
		return handleRunFlowWithProject(ctx, a, projectPath, input)
	}

	if input.Path == "" {
		return nil, RunFlowOutput{}, errors.New("path is required (or name a kapi.yaml in project)")
	}

	targetLang := input.TargetLang
	if targetLang == "" {
		if info := a.ToolReg.ToolInfo(registry.ToolID(input.FlowName)); info != nil && info.DefaultLocale != "" {
			targetLang = string(info.DefaultLocale)
		} else {
			return nil, RunFlowOutput{}, fmt.Errorf("target_lang is required for flow %q", input.FlowName)
		}
	}

	sourceLang := input.SourceLang
	if sourceLang == "" {
		sourceLang = "en"
	}

	outputPath, err := executeFlow(ctx, a, input.FlowName, input.Path, sourceLang, targetLang, input.OutputPath, nil)
	if err != nil {
		return nil, RunFlowOutput{}, err
	}

	return nil, RunFlowOutput{
		FlowName:   input.FlowName,
		InputPath:  input.Path,
		OutputPath: outputPath,
	}, nil
}

// firstInput returns the first resolved content file that holds values, or ""
// when every file is declared for its comments alone.
func firstInput(resolved []project.ResolvedFile) string {
	for _, rf := range resolved {
		if !rf.CommentsOnly() {
			return rf.Path
		}
	}
	return ""
}

func handleRunFlowWithProject(ctx context.Context, a *cli.App, projectPath string, input RunFlowInput) (*mcp.CallToolResult, RunFlowOutput, error) {
	proj, err := a.LoadProjectInteractive(ctx, projectPath, cli.LoadProjectInteractiveOptions{
		AssumeYes: a.AssumeYes,
	})
	if err != nil {
		return nil, RunFlowOutput{}, fmt.Errorf("load project: %w", err)
	}

	pctx := project.NewProjectContext(proj, projectPath)

	// Apply project defaults for languages.
	sourceLang := input.SourceLang
	if sourceLang == "" {
		sourceLang = string(pctx.SourceLocale)
	}
	if sourceLang == "" {
		sourceLang = "en"
	}

	targetLang := input.TargetLang
	if targetLang == "" && len(pctx.TargetLocales) > 0 {
		targetLang = string(pctx.TargetLocales[0])
	}
	if targetLang == "" {
		if info := a.ToolReg.ToolInfo(registry.ToolID(input.FlowName)); info != nil && info.DefaultLocale != "" {
			targetLang = string(info.DefaultLocale)
		} else {
			return nil, RunFlowOutput{}, fmt.Errorf("target_lang is required for flow %q", input.FlowName)
		}
	}

	// Resolve the flow as `kapi run` does: a built-in name runs the built-in,
	// and any other name the recipe's inline flow, then its `flows_dir:` file.
	flowName := input.FlowName
	pf, err := host.ResolveProjectFlow(proj, pctx.ProjectDir, flowName, nil)
	if err != nil {
		return nil, RunFlowOutput{}, err
	}
	if pf != nil && pf.Source != host.FlowSourceBuiltin {
		spec := pf.Spec
		// Use the first input file (from flag or content resolution).
		inputPath := input.Path
		if inputPath == "" {
			resolved, err := pctx.ResolveContent(a.FormatReg)
			if err != nil {
				return nil, RunFlowOutput{}, fmt.Errorf("resolve content: %w", err)
			}
			inputPath = firstInput(resolved)
			if inputPath == "" {
				return nil, RunFlowOutput{}, errors.New("no input files. Specify path or add content patterns")
			}
		}
		// Project flow: assemble the tool chain through the host so the
		// AD-006 placement gate, per-step config resolution, project bindings
		// and the redaction policy that governs the input file all apply, as
		// they do on the CLI.
		flowTools, cleanup, err := a.BuildProjectFlowTools(ctx, flowName, spec, pctx, projectPath, inputPath, sourceLang, targetLang)
		if err != nil {
			return nil, RunFlowOutput{}, err
		}
		defer cleanup()
		readHook, release, err := a.FlowReadHook(ctx, spec, pctx, projectPath, sourceLang)
		if err != nil {
			return nil, RunFlowOutput{}, err
		}
		defer release()
		outputPath, err := executeFlowWithTools(ctx, a, flowName, inputPath, sourceLang, targetLang, input.OutputPath, flowTools, pctx, readHook)
		if err != nil {
			return nil, RunFlowOutput{}, err
		}
		return nil, RunFlowOutput{FlowName: flowName, InputPath: inputPath, OutputPath: outputPath}, nil
	}

	// Built-in flow.
	inputPath := input.Path
	if inputPath == "" {
		resolved, err := pctx.ResolveContent(a.FormatReg)
		if err != nil {
			return nil, RunFlowOutput{}, fmt.Errorf("resolve content: %w", err)
		}
		inputPath = firstInput(resolved)
		if inputPath == "" {
			return nil, RunFlowOutput{}, errors.New("no input files. Specify path or add content patterns")
		}
	}

	outputPath, err := executeFlow(ctx, a, flowName, inputPath, sourceLang, targetLang, input.OutputPath, pctx)
	if err != nil {
		return nil, RunFlowOutput{}, err
	}
	return nil, RunFlowOutput{FlowName: flowName, InputPath: inputPath, OutputPath: outputPath}, nil
}

// handleListFlows lists what `kapi flows` lists for the project the call
// names (host.FlowList), each name once for the flow run_flow and `kapi run`
// resolve it to.
func handleListFlows(ctx context.Context, a *cli.App, input ListFlowsInput) (*mcp.CallToolResult, ListFlowsOutput, error) {
	recipePath, err := a.ResolveMCPCallProject(ctx, input.Project)
	if err != nil {
		return nil, ListFlowsOutput{}, err
	}
	flows, err := host.FlowList(recipePath)
	out := ListFlowsOutput{Flows: make([]FlowEntry, 0, len(flows))}
	if err != nil {
		out.Warning = err.Error()
	}
	for _, f := range flows {
		out.Flows = append(out.Flows, FlowEntry{
			Name:        f.Name,
			Description: f.Description,
			Source:      host.FlowSource(f, recipePath),
			Path:        f.Path,
			Steps:       f.Steps,
		})
	}
	out.Total = len(out.Flows)
	return nil, out, nil
}

func handleListTools(a *cli.App) (*mcp.CallToolResult, ListToolsOutput, error) {
	var entries []ToolEntry
	if a.ToolReg != nil {
		for _, entry := range a.ToolReg.CLITools() {
			desc := entry.Info.Description
			if desc == "" {
				desc = entry.Info.DisplayName
			}
			entries = append(entries, ToolEntry{
				Name:        string(entry.Info.Name),
				Description: desc,
				Source:      entry.Info.Source,
			})
		}
	}
	return nil, ListToolsOutput{Tools: entries, Total: len(entries)}, nil
}

func handlePseudoTranslate(ctx context.Context, a *cli.App, input PseudoTranslateInput) (*mcp.CallToolResult, RunFlowOutput, error) {
	targetLang := input.TargetLang
	if targetLang == "" {
		if info := a.ToolReg.ToolInfo(registry.ToolID("pseudo-translate")); info != nil && info.DefaultLocale != "" {
			targetLang = string(info.DefaultLocale)
		} else {
			targetLang = "qps"
		}
	}

	outputPath, err := executeFlow(ctx, a, "pseudo-translate", input.Path, "en", targetLang, input.OutputPath, nil)
	if err != nil {
		return nil, RunFlowOutput{}, err
	}

	return nil, RunFlowOutput{
		FlowName:   "pseudo-translate",
		InputPath:  input.Path,
		OutputPath: outputPath,
	}, nil
}

// --- Shared helpers ---

// executeFlow runs a built-in flow on a file and writes the result. The tool
// chain is assembled by the host so the AD-006 placement gate, data-flow
// validation and per-node config all apply.
func executeFlow(ctx context.Context, a *cli.App, flowName, inputPath, sourceLang, targetLang, outputPath string, pctx *project.ProjectContext) (string, error) {
	build := a.BuildFlowTools
	if pctx != nil {
		// The project of the call settles the redaction policy and the tool
		// settings. The App's own project is the one the server started in.
		build = func(flowName, inputPath, src, tgt string, _ ...host.Command) ([]tool.Tool, func(), error) {
			return a.BuildFlowToolsIn(pctx, flowName, inputPath, src, tgt)
		}
	}
	flowTools, cleanup, err := build(flowName, inputPath, sourceLang, targetLang)
	if err != nil {
		return "", err
	}
	defer cleanup()
	return executeFlowWithTools(ctx, a, flowName, inputPath, sourceLang, targetLang, outputPath, flowTools, pctx, nil)
}

// executeFlowWithTools runs the chain on one file. readHook is what a project's
// flow does to each block as it is read (host.App.FlowReadHook), nil for none.
func executeFlowWithTools(ctx context.Context, a *cli.App, flowName, inputPath, sourceLang, targetLang, outputPath string, flowTools []tool.Tool, pctx *project.ProjectContext, readHook func(string, *model.Block)) (string, error) {
	// Compute output path if not specified.
	named := outputPath != ""
	if outputPath == "" {
		ext := filepath.Ext(inputPath)
		base := inputPath[:len(inputPath)-len(ext)]
		outputPath = fmt.Sprintf("%s_%s%s", base, targetLang, ext)
	}

	encoding := "UTF-8"
	if pctx != nil && pctx.Encoding != "" {
		encoding = pctx.Encoding
	}

	// The documents commit through the file home a change set commits
	// through, and a project's record keeps what the run changed.
	root := ""
	if pctx != nil {
		root = pctx.ProjectDir
	}
	home, docs := a.FlowDocuments(ctx, root, model.LocaleID(sourceLang))
	if root != "" {
		if err := outputInside(root, outputPath); err != nil {
			return "", err
		}
	} else {
		// Outside a project the destination lies under a directory a person
		// chose, and the home commits through that directory as its root.
		writeRoot, err := writeRootFor(writeRootsFrom(ctx), outputPath, inputPath, named)
		if err != nil {
			return "", err
		}
		home = filehome.New(nil, filehome.Options{Root: writeRoot})
	}
	runner := flow.NewFileRunner(flow.FileRunnerConfig{
		FormatReg:    a.FormatReg,
		SourceLocale: model.LocaleID(sourceLang),
		Encoding:     encoding,
		Home:         home,
		Documents:    docs,

		SeedBlockState: readHook,
		ConfigureReader: func(reader format.DataFormatReader, fmtName registry.FormatID) error {
			if pctx != nil {
				return pctx.ConfigureReader(reader, string(fmtName))
			}
			return nil
		},
		ConfigureWriter: func(writer format.DataFormatWriter, fmtName registry.FormatID) error {
			if pctx != nil {
				return pctx.ConfigureWriter(writer, string(fmtName))
			}
			return nil
		},
	})

	if err := runner.RunFile(ctx, flowName, flowTools, inputPath, outputPath, targetLang); err != nil {
		return "", err
	}

	return outputPath, nil
}

// outputInside refuses an output path outside the project at root, after
// links are resolved. The path is a tool argument, which an agent writes, so
// it never permits a destination outside the project the way a path a person
// types after -o does.
func outputInside(root, outputPath string) error {
	if root == "" {
		return nil
	}
	under, escape := underRoots([]string{root}, outputPath)
	switch {
	case under != "":
		return nil
	case escape != nil:
		return fmt.Errorf("output_path: %w", escape)
	default:
		return fmt.Errorf("output_path: %q lies outside the project. Name an output_path inside the project", outputPath)
	}
}
