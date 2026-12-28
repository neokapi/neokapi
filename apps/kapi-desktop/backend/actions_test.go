package backend

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host/telemetry"
)

// readsOnly matches the methods of App that read and change nothing, by the
// first word of their name. A method that changes something has another one.
var readsOnly = regexp.MustCompile(`^(Get|List|Is|Search|Inspect|Lookup|Browse|Validate|Preview|Detect|Check)([A-Z]|$)`)

// notCounted lists the other methods of App that count no action, by reason.
var notCounted = map[string][]string{
	"reads and changes nothing": {
		"AgentContextAt", "AgentHosts", "AssistantsView", "ChannelMap", "ContextAt", "ContextFeed", "ContextGoverns",
		"ContextLives", "ContextMap", "ContextOptions", "ContextRelates", "ContextResetScope", "ContextSearch",
		"ContextWidenReach", "DeeperLookModel", "Describe", "DocumentPicture", "History", "KeptRules",
		"LastProjectChecks", "MatchContent", "MediaDataURL", "OverviewSummary", "Passage", "PendingCheckoutState",
		"PendingExecTrust", "ProjectContextAtlas", "ProjectContextDigest", "ProjectPoints", "ProjectVoice", "Read",
		"ReaderFile", "ReaderRules", "RecipeGovernance", "RenderFormatConfig", "ReviewCounts", "ReviewQueue",
		"RulesDecideConsequence", "RulesDecideView", "RulesFiles", "ShareView", "T", "VenuePreview",
		"VoiceFieldValues", "VoiceStarterPack", "VoiceStarterPacks", "WorkspaceRemovalFor", "WorkspaceRules",
		"WrittenBackFile",
	},
	"the app calls it by itself": {
		"AcknowledgeClose", "CancelClose", "ConfirmClose", "LoadPlugins", "MarkCheckoutStateShown",
		"MarkProjectContextDigestSeen", "ReportClick", "ReportUsage", "RunFirstChecks", "SaveSessionState", "ServiceShutdown",
		"ServiceStartup", "SetApplication", "SetLocale", "SetUnsavedTabs", "StartTelemetry", "SyncProjectStore",
	},
	"the app also calls it by itself, at a start or after another action, and the page view is reported": {
		"CloseMemory", "CloseProject", "CloseTerms", "OpenMemory", "OpenProject", "OpenTerms",
	},
	"a no is never reported, and a yes shows in the events that follow": {"SetTelemetryEnabled"},
}

// appMethod is what the source of one exported method of App calls.
type appMethod struct {
	actions []string // the names given to actionUsed
	calls   []string // other methods of App
}

// appMethods reads the methods that Wails offers to the window from the source
// of this package.
func appMethods(t *testing.T) map[string]appMethod {
	t.Helper()
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	methods := map[string]appMethod{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		require.NoError(t, err)
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || receiver(fn) != "App" {
				continue
			}
			methods[fn.Name.Name] = methodBody(t, fn)
		}
	}
	return methods
}

func receiver(fn *ast.FuncDecl) string {
	typ := fn.Recv.List[0].Type
	if star, ok := typ.(*ast.StarExpr); ok {
		typ = star.X
	}
	id, _ := typ.(*ast.Ident)
	if id == nil {
		return ""
	}
	return id.Name
}

func methodBody(t *testing.T, fn *ast.FuncDecl) appMethod {
	t.Helper()
	var m appMethod
	if fn.Body == nil || len(fn.Recv.List[0].Names) == 0 {
		return m
	}
	self := fn.Recv.List[0].Names[0].Name
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if x, ok := sel.X.(*ast.Ident); !ok || x.Name != self {
			return true
		}
		if sel.Sel.Name != "actionUsed" {
			m.calls = append(m.calls, sel.Sel.Name)
			return true
		}
		if lit, ok := call.Args[0].(*ast.BasicLit); ok {
			action, err := strconv.Unquote(lit.Value)
			require.NoError(t, err)
			m.actions = append(m.actions, action)
		}
		return true
	})
	return m
}

// counts returns the methods through which a call of name counts an action:
// itself, or methods of App that it calls.
func counts(methods map[string]appMethod, name string, seen map[string]bool) []string {
	if seen[name] {
		return nil
	}
	seen[name] = true
	m := methods[name]
	var by []string
	if len(m.actions) > 0 || name == "changesUsed" || name == "languagesUsed" {
		by = append(by, name)
	}
	for _, called := range m.calls {
		by = append(by, counts(methods, called, seen)...)
	}
	return by
}

// Every method that the window calls is either counted as an action, or in
// notCounted with a reason. A new method that changes something fails here
// until it has an action in host/telemetry/actions.json.
func TestEveryMethodIsAnActionOrHasAReason(t *testing.T) {
	methods := appMethods(t)
	excepted := map[string]string{}
	for reason, names := range notCounted {
		for _, name := range names {
			assert.Contains(t, methods, name, "notCounted lists a method that the app does not have")
			assert.Empty(t, excepted[name], "%s is listed twice", name)
			assert.False(t, readsOnly.MatchString(name), "%s needs no entry", name)
			excepted[name] = reason
		}
	}
	for name := range methods {
		if !ast.IsExported(name) {
			continue
		}
		direct := methods[name].actions
		if excepted[name] != "" || readsOnly.MatchString(name) {
			assert.Empty(t, direct, "%s counts an action and is listed as one that does not", name)
			continue
		}
		by := counts(methods, name, map[string]bool{})
		by = slices.DeleteFunc(by, func(n string) bool { return n == "languagesUsed" }) // in addition to the action itself
		if name == "UpdateProject" {
			assert.Empty(t, by) // it passes edits of the project on, and counts only a change of languages
			continue
		}
		assert.Len(t, by, 1, "%s must count one action: call actionUsed in it, or add it to notCounted with a reason", name)
	}
}

// The list has the actions that the app counts, no more and no fewer.
func TestTheListOfActionsIsWhatTheAppCounts(t *testing.T) {
	counted := map[string]bool{}
	for _, m := range appMethods(t) {
		for _, action := range m.actions {
			counted[action] = true
		}
	}
	for _, action := range []string{"approve", "reject", "edit_text", "edit_translation"} { // changeAction
		counted[action] = true
	}
	window, err := os.ReadFile("../frontend/src/analytics.ts")
	require.NoError(t, err)
	union := regexp.MustCompile(`type WindowAction =([^;]+);`).FindSubmatch(window)
	require.NotNil(t, union)
	for _, m := range regexp.MustCompile(`"([a-z_]+)"`).FindAllSubmatch(union[1], -1) {
		counted[string(m[1])] = true
	}
	assert.Equal(t, telemetry.Actions(), slices.Sorted(maps.Keys(counted)))
}

// actionsOf are the counts of the events that wait to be sent.
func actionsOf(t *testing.T) map[string]int {
	t.Helper()
	got := map[string]int{}
	for _, stored := range storedUsage(t) {
		var e struct {
			Event      string `json:"event"`
			Properties struct {
				Action string `json:"action"`
				Calls  int    `json:"calls"`
			} `json:"properties"`
		}
		require.NoError(t, json.Unmarshal([]byte(stored), &e))
		if e.Event == telemetry.EventActionUsed {
			got[e.Properties.Action] += e.Properties.Calls
		}
	}
	return got
}

func TestActionsAreReportedWhenTheAppCloses(t *testing.T) {
	usageApp(t)
	app := newTestApp(t)
	app.SetTheme("dark")
	require.NoError(t, app.SetTelemetryEnabled(true))
	app.SetTheme("light")
	app.SetTheme("dark")
	app.ReportUsage(telemetry.EventActionUsed, map[string]any{"action": "approve_all_passing"})
	app.ReportUsage(telemetry.EventActionUsed, map[string]any{"action": "acme-secret"})
	app.usage.sent = time.Now() // the events stay in the folder
	app.ReportUsage(telemetry.EventPageview, map[string]any{"route": "home"})
	assert.Empty(t, actionsOf(t), "the counts wait for the end of the session")

	require.NoError(t, app.ServiceShutdown())
	assert.Equal(t, map[string]int{"change_theme": 2, "approve_all_passing": 1}, actionsOf(t),
		"nothing from before the answer, and no name from outside the list")
	assert.NotContains(t, strings.Join(storedUsage(t), "\n"), "acme")
}

// An app that stays open reports its counts once a day.
func TestActionsAreReportedAfterADay(t *testing.T) {
	app, _ := usageApp(t)
	require.NoError(t, app.SetTelemetryEnabled(true))
	app.SetTheme("light")
	app.usage.sent = time.Now()
	wait := reportActionsAfter
	t.Cleanup(func() { reportActionsAfter = wait })
	reportActionsAfter = time.Nanosecond
	app.ReportUsage(telemetry.EventPageview, map[string]any{"route": "home"})
	assert.Equal(t, map[string]int{"change_theme": 1}, actionsOf(t))
}

// The command line can store the yes while the app runs.
func TestActionsBeforeAYesAreNotReported(t *testing.T) {
	usageApp(t)
	app := newTestApp(t)
	app.SetTheme("light")
	require.NoError(t, telemetry.SetConsent(sharedKapiConfig(), true))
	require.NoError(t, app.ServiceShutdown())
	assert.Empty(t, storedUsage(t))
}

func TestAnAddedLanguageIsAnAction(t *testing.T) {
	app, _ := usageApp(t)
	require.NoError(t, app.SetTelemetryEnabled(true))
	before := &project.KapiProject{Defaults: project.Defaults{TargetLanguages: []model.LocaleID{"nb"}}}
	after := &project.KapiProject{Defaults: project.Defaults{TargetLanguages: []model.LocaleID{"nb", "fr"}}}
	app.languagesUsed(before, after)
	app.languagesUsed(after, after)
	assert.Equal(t, map[string]int{"add_language": 1}, app.usage.actions.Take())
	app.languagesUsed(after, before)
	assert.Equal(t, map[string]int{"remove_language": 1}, app.usage.actions.Take())
}

// One change set counts each kind of action once, whatever it holds.
func TestAChangeSetIsCountedByWhatItDoes(t *testing.T) {
	app, _ := usageApp(t)
	require.NoError(t, app.SetTelemetryEnabled(true))
	at := func(locale model.LocaleID) change.Ref {
		return change.Ref{Edition: model.EditionKey{Locale: locale}}
	}
	decide := func(o change.Outcome) change.Op {
		return change.Op{Kind: change.KindDecide, At: at("nb"), Body: &change.Decide{Outcome: o}}
	}
	for _, tt := range []struct {
		op   change.Op
		want map[string]int
	}{
		{decide(change.OutcomeEstablish), map[string]int{"approve": 1}},
		{decide(change.OutcomeReject), map[string]int{"reject": 1}},
		{decide(change.OutcomeWithdraw), nil},
		{change.Op{Kind: change.KindSetContent, At: at("nb")}, map[string]int{"edit_translation": 1}},
		{change.Op{Kind: change.KindSetContent, At: at("en")}, map[string]int{"edit_text": 1}},
		{change.Op{Kind: change.KindReplaceText, At: at("")}, map[string]int{"edit_text": 1}},
		{change.Op{Kind: change.KindAnnotate, At: at("nb")}, nil},
	} {
		app.changesUsed(change.Set{Ops: []change.Op{tt.op, tt.op}}, "en")
		assert.Equal(t, tt.want, app.usage.actions.Take())
	}
}

// Clicks are kept only after a yes, and a no deletes those that wait.
func TestClicksFollowTheAnswer(t *testing.T) {
	app, srv := usageApp(t)
	click := telemetry.Click{Screen: "document", X: 300, Y: 120, Width: 1280, Height: 800}
	clicks := func() (n int) {
		for _, stored := range storedUsage(t) {
			n += strings.Count(stored, `"type":"click"`)
		}
		return n
	}
	report := func() { app.ReportUsage(telemetry.EventPageview, map[string]any{"route": "home"}) }

	app.ReportClick(click) // before the answer
	assert.NoDirExists(t, telemetry.SpoolDir())
	require.NoError(t, app.SetTelemetryEnabled(true))
	app.usage.sent = time.Now() // the events stay in the folder
	report()
	assert.Zero(t, clicks())

	app.ReportClick(click)
	app.ReportClick(telemetry.Click{Screen: "customer-acme", X: 300, Y: 120, Width: 1280, Height: 800})
	assert.Zero(t, clicks(), "a click waits for the next event")
	report()
	assert.Equal(t, 1, clicks())

	app.ReportClick(click)
	require.NoError(t, app.SetTelemetryEnabled(false))
	app.ReportClick(click)
	assert.NoDirExists(t, telemetry.SpoolDir())
	require.NoError(t, app.SetTelemetryEnabled(true))
	report()
	assert.Zero(t, clicks(), "nothing from before the no")

	app.ReportClick(click)
	app.reportUsageAtClose()
	assert.Equal(t, 1, clicks())
	assert.Empty(t, srv.events)
}
