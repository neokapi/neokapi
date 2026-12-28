//go:build !notelemetry

package telemetry

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// secret is a value that a person wrote: a path, a project's flow, a word.
const secret = "customer-acme/pricing.docx"

// recorded captures one event and returns the properties in the stored file,
// or nil when nothing was stored, with the text of the whole folder.
func recorded(t *testing.T, surface, name string, props map[string]any) (map[string]any, string) {
	t.Helper()
	cfg := answeredYes(t)
	setBuildInfo(t, "phc_test", "")
	New(cfg, Options{Surface: surface, Version: "1.0.0"}).Capture(name, props)

	var all strings.Builder
	var got map[string]any
	for _, file := range spooledIn(t, SpoolDir()) {
		data, err := os.ReadFile(filepath.Join(SpoolDir(), file))
		require.NoError(t, err)
		all.Write(data)
		var ev spooledEvent
		require.NoError(t, json.Unmarshal(data, &ev))
		got = ev.Properties
	}
	return got, all.String()
}

// One case for each field: a value from outside its list is never stored, and
// so never sent. A new field needs a case.
func TestAValueOutsideTheListIsNeverSent(t *testing.T) {
	tests := []struct {
		event, field string
		value, want  any
	}{
		{EventCommandRun, "command", secret, "other"},
		{EventCommandRun, "options", []string{"json", secret}, []any{"json", "other"}},
		{EventCommandRun, "formats_read", []string{"openxml", secret}, []any{"openxml", "plugin"}},
		{EventCommandRun, "formats_written", []string{secret, secret}, []any{"plugin"}},
		{EventCommandRun, "duration_bucket", secret, nil},
		{EventCommandRun, "exit_class", secret, nil},
		{EventMCPToolUsed, "tool", secret, "other"},
		{EventMCPToolUsed, "calls", secret, nil},
		{EventPageview, "route", "projects/" + secret, "other"},
		{EventFlowStarted, "flow", secret, "own"},
		{EventFlowCompleted, "flow", secret, "own"},
		{EventFlowCompleted, "outcome", secret, nil},
		{EventFlowCompleted, "duration_bucket", secret, nil},
		{EventFormatsUsed, "formats_read", []string{secret}, []any{"plugin"}},
		{EventFormatsUsed, "formats_written", []string{secret}, []any{"plugin"}},
		{EventActionUsed, "action", secret, nil},
		{EventActionUsed, "calls", secret, nil},
		{EventHeatmap, "$heatmap_data", map[string]any{"https://" + secret: []any{}}, nil},
		{EventHeatmap, "$viewport_width", secret, nil},
		{EventHeatmap, "$viewport_height", secret, nil},
	}
	tested := map[string]bool{}
	for _, tt := range tests {
		tested[tt.event+"."+tt.field] = true
		t.Run(tt.event+"."+tt.field, func(t *testing.T) {
			got, stored := recorded(t, surfaceOf(t, tt.event), tt.event, map[string]any{tt.field: tt.value})
			require.NotNil(t, got)
			assert.Equal(t, tt.want, got[tt.field])
			assert.NotContains(t, stored, "acme")
		})
	}
	for _, e := range Events {
		for _, f := range e.Fields {
			assert.True(t, tested[e.Name+"."+f.Name], "%s.%s has no case", e.Name, f.Name)
		}
	}
}

func surfaceOf(t *testing.T, event string) string {
	t.Helper()
	i := slices.IndexFunc(Events, func(e Event) bool { return e.Name == event })
	require.GreaterOrEqual(t, i, 0)
	return Events[i].Surface
}

// A value from the list is sent as it is.
func TestAListedValueIsSent(t *testing.T) {
	got, _ := recorded(t, SurfaceCLI, EventCommandRun, map[string]any{
		"command": "bowrain.push", "options": []string{"json"},
		"formats_read": []string{"html"}, "duration_bucket": "<1s", "exit_class": "ok",
	})
	assert.Equal(t, "bowrain.push", got["command"])
	assert.Equal(t, []any{"json"}, got["options"])
	assert.Equal(t, []any{"html"}, got["formats_read"])
	assert.NotContains(t, got, "formats_written", "an empty list is left out")

	got, _ = recorded(t, SurfaceCLI, EventMCPToolUsed, map[string]any{"tool": "check_file", "calls": 3})
	assert.Equal(t, "check_file", got["tool"])
	assert.InDelta(t, 3, got["calls"], 0)

	for _, flow := range []string{"up", "translate"} {
		got, _ = recorded(t, SurfaceDesktop, EventFlowStarted, map[string]any{"flow": flow})
		assert.Equal(t, flow, got["flow"])
	}
}

// An event or a field that the list does not have is dropped, and so is an
// event of the other program.
func TestAnUnlistedEventOrFieldIsDropped(t *testing.T) {
	got, _ := recorded(t, SurfaceCLI, "project_opened", map[string]any{"command": "check"})
	assert.Nil(t, got)
	got, _ = recorded(t, SurfaceCLI, EventPageview, map[string]any{"route": "home"})
	assert.Nil(t, got)

	got, stored := recorded(t, SurfaceCLI, EventCommandRun, map[string]any{"command": "check", "path": secret, "surface": secret})
	assert.NotContains(t, stored, "acme")
	assert.ElementsMatch(t,
		append([]string{"command"}, CommonFields...), slices.Collect(maps.Keys(got)))
}

func TestPluginNames(t *testing.T) {
	assert.Equal(t, "bowrain.push", PluginCommand("bowrain", "push"))
	assert.Equal(t, "bowrain.auth.token.create", PluginCommand("bowrain", "auth.token.create"))
	assert.Equal(t, "plugin", PluginCommand("bowrain", secret))
	assert.Equal(t, "plugin", PluginCommand("acme", "push"))
	assert.Equal(t, "bowrain.project_push", PluginMCPTool("bowrain", "project_push"))
	assert.Equal(t, "plugin", PluginMCPTool("acme", "project_push"))
}

func TestFormatUseCollectsEachFormatOnce(t *testing.T) {
	var u FormatUse
	u.Used("html", false)
	u.Used("html@1.2", false)
	u.Used("json", true)
	read, written := u.Take()
	assert.Equal(t, []string{"html"}, read)
	assert.Equal(t, []string{"json"}, written)
	read, written = u.Take()
	assert.Empty(t, read)
	assert.Empty(t, written)
}

func TestActionUseCountsUntilItIsTaken(t *testing.T) {
	var u ActionUse
	assert.Zero(t, u.Age())
	u.Used("approve")
	u.Used("approve")
	u.Used("run_checks")
	u.Used(secret)
	assert.Positive(t, u.Age())
	assert.Equal(t, map[string]int{"approve": 2, "run_checks": 1}, u.Take())
	assert.Empty(t, u.Take())
	assert.Zero(t, u.Age())
}

// clicksOf returns the $$heatmap events that wait to be sent, as PostHog reads
// their properties.
func clicksOf(t *testing.T) []map[string]any {
	t.Helper()
	var got []map[string]any
	for _, file := range spooledIn(t, SpoolDir()) {
		data, err := os.ReadFile(filepath.Join(SpoolDir(), file))
		require.NoError(t, err)
		assert.NotContains(t, string(data), "acme")
		var ev spooledEvent
		require.NoError(t, json.Unmarshal(data, &ev))
		require.Equal(t, EventHeatmap, ev.Event)
		got = append(got, ev.Properties)
	}
	return got
}

// PostHog draws a point that has a number for x and y, a type and target_fixed,
// in an event with a number for both sides of the window.
func TestClicksAreGroupedByScreen(t *testing.T) {
	cfg := answeredYes(t)
	setBuildInfo(t, "phc_test", "")
	var u ClickUse
	at := func(screen string, x, y int) Click {
		return Click{Screen: screen, X: x, Y: y, Width: 1280, Height: 803}
	}
	u.Add(at("document", 300, 121))
	u.Add(at("document", 1279, 802))
	u.Add(at("project", 20, 30))
	for _, dropped := range []Click{
		at("projects/"+secret, 20, 30), at("", 20, 30), at("checks", 20, 30),
		at("home", -1, 30), at("home", 20, -1), at("home", 1280, 30), at("home", 20, 803),
		{Screen: "home"}, {Screen: "home", X: 1, Y: 1, Width: 1 << 30, Height: 1 << 30},
	} {
		u.Add(dropped)
	}
	client := New(cfg, Options{Surface: SurfaceDesktop, Version: "1.0.0"})
	u.Capture(client)
	u.Capture(client)

	point := func(x, y float64) map[string]any {
		return map[string]any{"x": x, "y": y, "target_fixed": true, "type": "click"}
	}
	var data []any
	for _, props := range clicksOf(t) {
		data = append(data, props["$heatmap_data"])
		assert.InDelta(t, 1280, props["$viewport_width"], 0)
		assert.InDelta(t, 800, props["$viewport_height"], 0, "a multiple of 16")
	}
	assert.ElementsMatch(t, []any{
		map[string]any{"https://kapi-desktop.invalid/document": []any{point(304, 128), point(1280, 800)}},
		map[string]any{"https://kapi-desktop.invalid/project": []any{point(16, 32)}},
	}, data)
}

func TestClicksHaveALimit(t *testing.T) {
	cfg := answeredYes(t)
	setBuildInfo(t, "phc_test", "")
	var u ClickUse
	for range maxClicks + 5 {
		u.Add(Click{Screen: "home", X: 20, Y: 30, Width: 1280, Height: 800})
	}
	u.Capture(New(cfg, Options{Surface: SurfaceDesktop, Version: "1.0.0"}))
	total := 0
	for _, props := range clicksOf(t) {
		points := props["$heatmap_data"].(map[string]any)["https://kapi-desktop.invalid/home"].([]any)
		assert.LessOrEqual(t, len(points), maxClicksInEvent)
		total += len(points)
	}
	assert.Equal(t, maxClicks, total)
}

func TestClicksWithoutAClientAreForgotten(t *testing.T) {
	cfg := answeredYes(t)
	setBuildInfo(t, "phc_test", "")
	var u ClickUse
	u.Add(Click{Screen: "home", X: 20, Y: 30, Width: 1280, Height: 800})
	u.Capture(nil)
	u.Capture(New(cfg, Options{Surface: SurfaceDesktop, Version: "1.0.0"}))
	assert.Empty(t, clicksOf(t))
}

// docsPage tells people what kapi sends, so its tables list the events and
// fields of Events, no more and no fewer.
const docsPage = "../../web/docs/reference/telemetry.md"

func TestTheDocsPageListsEveryEventAndField(t *testing.T) {
	data, err := os.ReadFile(docsPage)
	require.NoError(t, err)
	page := string(data)

	want := map[string][]string{}
	for _, e := range Events {
		fields := []string{}
		for _, f := range e.Fields {
			fields = append(fields, f.Name)
		}
		want[e.Name] = fields
	}
	code := regexp.MustCompile("`([^`]+)`")
	got := map[string][]string{}
	for line := range strings.SplitSeq(section(t, page, "events"), "\n") {
		cells := strings.Split(line, "|")
		if len(cells) != 5 || !strings.HasPrefix(strings.TrimSpace(cells[1]), "`") {
			continue
		}
		name := code.FindStringSubmatch(cells[1])[1]
		require.NotContains(t, got, name, "listed twice")
		got[name] = []string{}
		for _, m := range code.FindAllStringSubmatch(cells[3], -1) {
			got[name] = append(got[name], m[1])
		}
	}
	assert.Equal(t, want, got)

	// The table below lists each property with its values, the common ones
	// included.
	properties := map[string]bool{}
	for _, name := range CommonFields {
		properties[name] = true
	}
	for _, e := range Events {
		for _, f := range e.Fields {
			properties[f.Name] = true
		}
	}
	var described []string
	for line := range strings.SplitSeq(section(t, page, "properties"), "\n") {
		if cells := strings.Split(line, "|"); len(cells) == 5 && strings.HasPrefix(strings.TrimSpace(cells[1]), "`") {
			for _, m := range code.FindAllStringSubmatch(cells[1], -1) {
				described = append(described, m[1])
			}
		}
	}
	assert.ElementsMatch(t, slices.Collect(maps.Keys(properties)), described)
}

// section returns the part of page below the heading with the id.
func section(t *testing.T, page, id string) string {
	t.Helper()
	_, rest, ok := strings.Cut(page, "{#"+id+"}")
	require.True(t, ok, "%s has no section %s", docsPage, id)
	body, _, _ := strings.Cut(rest, "\n## ")
	body, _, _ = strings.Cut(body, "\n### ")
	return body
}

func TestTheEmbeddedListsAreFilled(t *testing.T) {
	n := ShippedNames()
	for name, list := range map[string][]string{
		"commands": n.Commands, "options": n.Options, "formats": n.Formats,
		"flows": n.Flows, "mcp_tools": n.MCPTools, "routes": Routes(), "actions": Actions(),
	} {
		assert.NotEmpty(t, list, name)
		assert.True(t, slices.IsSorted(list), name)
	}
}
