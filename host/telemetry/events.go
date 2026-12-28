package telemetry

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
)

// The programs that send events, as the surface property.
const (
	SurfaceCLI     = "cli"
	SurfaceDesktop = "kapi-desktop"
)

// The events. Events lists them with their fields.
const (
	EventCommandRun    = "cli_command_run"
	EventMCPToolUsed   = "mcp_tool_used"
	EventAppOpened     = "app_opened"
	EventPageview      = "$pageview"
	EventFlowStarted   = "flow_run_started"
	EventFlowCompleted = "flow_run_completed"
	EventFormatsUsed   = "formats_used"
	EventActionUsed    = "app_action_used"
	EventHeatmap       = "$$heatmap"
)

// Event is one event that a program may send. Capture drops an event that is
// not in Events, and a field that the event does not list.
type Event struct {
	Name    string
	Surface string
	// When is the moment at which the program records the event.
	When   string
	Fields []Field
}

// Field is one property of an event. Its values come from a list in this
// program. Capture never sends a value from outside that list.
type Field struct {
	Name string
	// Values returns the whole list. It is nil for a count.
	Values func() []string
	// Clean makes the value that is sent for a field that is neither a count nor
	// from a list. It returns nil when nothing is sent.
	Clean func(value any) any
	// Other is sent in place of a value that is not in the list. When it is
	// empty, Capture leaves the value out.
	Other string
	// Many marks a field that has several values at once.
	Many bool
}

// Events is every event that kapi and Kapi Desktop may send.
// web/docs/reference/telemetry.md lists the same events and fields, and a test
// compares the two.
var Events = []Event{
	{
		Name: EventCommandRun, Surface: SurfaceCLI, When: "a command ends",
		Fields: []Field{
			{Name: "command", Values: commandValues, Other: "other"},
			{Name: "options", Values: func() []string { return ShippedNames().Options }, Other: "other", Many: true},
			formatsField("formats_read"),
			formatsField("formats_written"),
			{Name: "duration_bucket", Values: listed("<100ms", "<1s", "<10s", "<60s", ">=60s")},
			{Name: "exit_class", Values: listed("ok", "error", "usage")},
		},
	},
	{
		Name: EventMCPToolUsed, Surface: SurfaceCLI, When: "a kapi mcp session ends, once for each tool that was called",
		Fields: []Field{
			{Name: "tool", Values: mcpToolValues, Other: "other"},
			{Name: "calls"},
		},
	},
	{Name: EventAppOpened, Surface: SurfaceDesktop, When: "the app starts"},
	{
		Name: EventPageview, Surface: SurfaceDesktop, When: "a page opens",
		Fields: []Field{{Name: "route", Values: Routes, Other: "other"}},
	},
	{
		Name: EventFlowStarted, Surface: SurfaceDesktop, When: "a flow or an update starts",
		Fields: []Field{flowField},
	},
	{
		Name: EventFlowCompleted, Surface: SurfaceDesktop, When: "a flow or an update ends",
		Fields: []Field{
			flowField,
			{Name: "outcome", Values: listed("completed", "failed", "canceled")},
			{Name: "duration_bucket", Values: listed("<1s", "<10s", "<60s", ">=60s", "unknown")},
		},
	},
	{
		Name: EventFormatsUsed, Surface: SurfaceDesktop, When: "another page opens, a flow starts or ends, or the app closes, after the app has read or written files",
		Fields: []Field{formatsField("formats_read"), formatsField("formats_written")},
	},
	{
		Name: EventActionUsed, Surface: SurfaceDesktop, When: "the app closes, or once a day while it stays open, once for each action that was used",
		Fields: []Field{{Name: "action", Values: Actions}, {Name: "calls"}},
	},
	{
		Name: EventHeatmap, Surface: SurfaceDesktop, When: "another page opens, a flow starts or ends, or the app closes, after clicks on a screen of HeatmapScreens",
		Fields: []Field{{Name: "$heatmap_data", Clean: cleanClicks}, {Name: "$viewport_width"}, {Name: "$viewport_height"}},
	},
}

// CommonFields are the properties of every event.
var CommonFields = []string{"app_version", "os", "arch", "surface", "$lib", "$ip", "$geoip_disable"}

// flowField has the id of one of our flows, "up" for an update of the project,
// or "own" for a flow that the project defines.
var flowField = Field{
	Name:   "flow",
	Values: func() []string { return append(slices.Clone(ShippedNames().Flows), "up") },
	Other:  "own",
}

func formatsField(name string) Field {
	return Field{Name: name, Values: func() []string { return ShippedNames().Formats }, Other: OtherPlugin, Many: true}
}

// commandValues lists the built-in commands, the commands of our plugins, and
// "root" for kapi without a command.
func commandValues() []string {
	names := append(slices.Clone(ShippedNames().Commands), "root")
	return withPlugins(names, func(p PluginNames) []string { return p.Commands })
}

func mcpToolValues() []string {
	return withPlugins(ShippedNames().MCPTools, func(p PluginNames) []string { return p.MCPTools })
}

func listed(values ...string) func() []string {
	return func() []string { return values }
}

// Routes lists the names under which Kapi Desktop counts its pages. A test of
// the app compares routes.json with the pages it has
// (apps/kapi-desktop/frontend/src/lib/places.ts).
var Routes = sync.OnceValue(func() []string {
	var routes []string
	if err := json.Unmarshal(routesJSON, &routes); err != nil {
		panic("telemetry: routes.json: " + err.Error()) // embedded, and read by a test
	}
	return routes
})

//go:embed routes.json
var routesJSON []byte

// sent returns the properties of the event name that kapi sends for props, and
// false when surface has no such event. The result contains only fields that
// the event lists, with values from the list of each field.
func sent(surface, name string, props map[string]any) (map[string]any, bool) {
	i := slices.IndexFunc(Events, func(e Event) bool { return e.Name == name && e.Surface == surface })
	if i < 0 {
		return nil, false
	}
	out := map[string]any{}
	for _, f := range Events[i].Fields {
		value, ok := props[f.Name]
		if !ok {
			continue
		}
		if v := f.clean(value); v != nil {
			out[f.Name] = v
		}
	}
	return out, true
}

// clean returns the value that is sent for value, or nil when none is.
func (f Field) clean(value any) any {
	switch {
	case f.Clean != nil:
		return f.Clean(value)
	case f.Values == nil:
		if n, ok := value.(int); ok && n > 0 {
			return n
		}
		return nil
	case f.Many:
		values, _ := value.([]string)
		listed := f.Values()
		var out []string
		for _, v := range values {
			if !slices.Contains(listed, v) {
				v = f.Other
			}
			if v != "" && !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
		if out == nil {
			return nil
		}
		slices.Sort(out)
		return out
	default:
		v := fmt.Sprint(value)
		if s, ok := value.(string); ok && slices.Contains(f.Values(), s) {
			return s
		}
		if v == "" || f.Other == "" {
			return nil
		}
		return f.Other
	}
}
