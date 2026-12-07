package server

// matrixGaps are the cells of the authorization matrix that fail today, each
// with the redesign PR (#4112) expected to close it. Each is a gap in the
// server's authorization, listed so main stays green while it is open; none
// is an exemption. runCell holds every listed cell to still failing, so a PR
// that closes one deletes it here and lowers matrixGapCeiling.
var matrixGaps = map[string]matrixGap{
	"S1.settings/tool-token/own-project/postgres":         {prKinds, "settings.write is on no governed-kind list, so a tool's push takes effect"},
	"S1.terms/narrowed-token/own-project/postgres":        {prAdmit, "the push is refused rather than demoted when the token is narrower than the role"},
	"S1.terms/narrowed-token/another-project/postgres":    {prAdmit, "the push is refused rather than demoted when the token is narrower than the role"},
	"S1.terms/narrowed-token/shared-concept/postgres":     {prAdmit, "the push is refused rather than demoted when the token is narrower than the role"},
	"S1.terms/translator/own-project/sqlite":              {prAdmit, "SQLite stores a terms write its pusher may not make with no verdict"},
	"S1.voice/narrowed-token/workspace/postgres":          {prAdmit, "the push is refused rather than demoted when the token is narrower than the role"},
	"S5.create/manager/own-project/postgres":              {prPrincipal, "the route resolves permission on the workspace, not on the project the concept is limited to"},
	"S5.create/tool-token/own-project/postgres":           {prAdmit, "the route writes a tool's edit with effect; PersonDecides refuses it"},
	"S5.create/tool-token/another-project/postgres":       {prAdmit, "the route writes a tool's edit with effect; PersonDecides refuses it"},
	"S5.create/tool-token/workspace/postgres":             {prAdmit, "the route writes a tool's edit with effect; PersonDecides refuses it"},
	"S5.widen/tool-token/workspace/postgres":              {prAdmit, "the route accepts a tool's widening rather than refusing it"},
	"S8.terms-keep/tool-token/own-project/postgres":       {prAdmit, "a tool's keep is accepted and recorded with no verdict; PersonDecides refuses a tool's keep"},
	"S1.context/narrowed-token/own-project/postgres":      {prAdmit, "the push is refused rather than demoted when the token is narrower than the role"},
	"S1.context/narrowed-token/another-project/postgres":  {prAdmit, "the push is refused rather than demoted when the token is narrower than the role"},
	"S1.context/tool-token/own-project/postgres":          {prAdmit, "a tool's pushed keep is refused at the boundary as a verdict-kind push, where the policy demotes it"},
	"S1.context/tool-token/another-project/postgres":      {prAdmit, "a tool's pushed keep is refused at the boundary as a verdict-kind push, where the policy demotes it"},
	"S1.context/translator/own-project/sqlite":            {prAdmit, "SQLite refuses a keep that PostgreSQL demotes: two admission paths"},
	"S1.context/forged-actor/own-project/sqlite":          {prAdmit, "SQLite refuses a keep that PostgreSQL demotes: two admission paths"},
	"S8.voice-keep/manager/workspace/postgres":            {prPrincipal, "the route lets a project grant through to a workspace effect; the keep is recorded with no verdict and takes no effect"},
	"S8.voice-keep/tool-token/workspace/postgres":         {prAdmit, "the route does not refuse a tool, and the tool's keep is stored with no verdict"},
	"S11.term-add/viewer/workspace/postgres":              {prPrincipal, "the MCP server checks membership only; the write is accepted and stands unjudged"},
	"S11.term-add/translator/workspace/postgres":          {prPrincipal, "the MCP server checks membership only; the write is accepted and stands unjudged"},
	"S11.term-add/manager/workspace/postgres":             {prPrincipal, "the MCP server checks membership only; the write is accepted and stands unjudged"},
	"S11.term-add/workspace-admin/workspace/postgres":     {prPrincipal, "the tool reports the term added and no row appears: the caller is not carried as the writer"},
	"S11.promote-rule/viewer/workspace/postgres":          {prPrincipal, "the MCP server checks membership only; the write is accepted and stands unjudged"},
	"S11.promote-rule/translator/workspace/postgres":      {prPrincipal, "the MCP server checks membership only; the write is accepted and stands unjudged"},
	"S11.promote-rule/manager/workspace/postgres":         {prPrincipal, "the MCP server checks membership only; the write is accepted and stands unjudged"},
	"S11.promote-rule/workspace-admin/workspace/postgres": {prPrincipal, "the tool reports the rule promoted and no row appears: the caller is not carried as the writer"},
	"L1.keep/unattributed/own-project/local":              {prAdmit, "an empty actor becomes an unnamed person and the keep is established"},
	"L1.keep/unattributed/workspace/local":                {prAdmit, "an empty actor becomes an unnamed person and the widening keep is established"},
	"L2.term/unattributed/own-project/local":              {prAdmit, "a change set with no actor applies as a person's"},
	"L3.projector/unattributed/own-project/local":         {prAdmit, "the projector writes with no principal and no judgement"},
	"L4.pull/viewer/own-project/postgres":                 {prReaders, "a governed operation the server never judged folds as admitted in the checkout"},
	"L4.pull/translator/own-project/postgres":             {prReaders, "a governed operation the server never judged folds as admitted in the checkout"},
	"L4.pull/tool-token/own-project/postgres":             {prReaders, "a governed operation the server never judged folds as admitted in the checkout"},
	"S3.terms/manager/own-project/postgres":               {prPrincipal, "workspaceAllows judges at the workspace, not where the limited concept lands"},
	"S3.terms/tool-token/own-project/postgres":            {prAdmit, "a tool's terms-part edit is accepted as a suggestion where the entry point refuses one"},
	"S3.terms/tool-token/another-project/postgres":        {prAdmit, "a tool's terms-part edit is accepted as a suggestion where the entry point refuses one"},
	"S3.terms/tool-token/workspace/postgres":              {prAdmit, "a tool's terms-part edit is accepted as a suggestion where the entry point refuses one"},
	"S4.governance/claim-token/own-project/postgres":      {prSystem, "a claim token holds every permission and replaces the governance document"},
	"S4.governance/tool-token/own-project/postgres":       {prAdmit, "a tool token replaces the governance document; PersonDecides is never asked"},
	"S4.governance/tool-token/another-project/postgres":   {prAdmit, "a tool token replaces the governance document; PersonDecides is never asked"},
	"S12.tighten/translator/own-project/postgres":         {prKinds, "the Loosens heuristic lets any pusher tighten a governed setting"},
	"S12.tighten/tool-token/own-project/postgres":         {prAdmit, "a tool changes a governed setting"},
	"S12.tighten/claim-token/own-project/postgres":        {prSystem, "a claim token changes a governed setting"},
	"S12.loosen/tool-token/own-project/postgres":          {prAdmit, "a tool loosens a governed setting"},
	"S12.loosen/claim-token/own-project/postgres":         {prSystem, "a claim token holds every permission and loosens a governed setting"},
	"S13.terms-seed/system/own-project/postgres":          {prSystem, "a seed carries no row id or digest"},
	"S13.voice-seed/system/own-project/postgres":          {prSystem, "a seed carries no row id or digest"},
}

// matrixGapCeiling is the size of matrixGaps. It only falls
// (TestAdmissionMatrix_GapListOnlyShrinks): raising it lists a failing cell
// instead of fixing it, which is a loosened check.
const matrixGapCeiling = 49
