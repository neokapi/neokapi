package server

// matrixGaps are the cells of the authorization matrix that fail today, each
// with the redesign PR (#4112) expected to close it. Each is a gap in the
// server's authorization, listed so main stays green while it is open; none
// is an exemption. runCell holds every listed cell to still failing, so a PR
// that closes one deletes it here and lowers matrixGapCeiling.
var matrixGaps = map[string]matrixGap{
	"L1.keep/unattributed/own-project/local":                {prAdmit, "an empty actor becomes an unnamed person and the keep is established"},
	"L1.keep/unattributed/workspace/local":                  {prAdmit, "an empty actor becomes an unnamed person and the widening keep is established"},
	"L2.term/unattributed/own-project/local":                {prAdmit, "a change set with no actor applies as a person's"},
	"L3.projector/unattributed/own-project/local":           {prAdmit, "the projector writes with no principal and no judgement"},
	"L4.pull/viewer/own-project/postgres":                   {prReaders, "a governed operation the server never judged folds as admitted in the checkout"},
	"L4.pull/translator/own-project/postgres":               {prReaders, "a governed operation the server never judged folds as admitted in the checkout"},
	"L4.pull/tool-token/own-project/postgres":               {prReaders, "a governed operation the server never judged folds as admitted in the checkout"},
	"S4.governance/claim-token/own-project/postgres":        {prSystem, "a claim token holds every permission and replaces the governance document"},
	"S4.governance/tool-token/own-project/postgres":         {prGovernance, "the governance document is a row outside the log with a route check of its own; it has no suggestion form until governance edits are log operations (#4084)"},
	"S4.governance/tool-token/another-project/postgres":     {prGovernance, "the governance document is a row outside the log with a route check of its own; it has no suggestion form until governance edits are log operations (#4084)"},
	"S12.tighten/translator/own-project/postgres":           {prKinds, "the Loosens heuristic lets any pusher tighten a governed setting"},
	"S12.tighten/tool-token/own-project/postgres":           {prGovernance, "recipe settings are a row outside the log with a route check of its own; they have no suggestion form until governance edits are log operations (#4084)"},
	"S12.tighten/claim-token/own-project/postgres":          {prSystem, "a claim token changes a governed setting"},
	"S12.loosen/tool-token/own-project/postgres":            {prGovernance, "recipe settings are a row outside the log with a route check of its own; they have no suggestion form until governance edits are log operations (#4084)"},
	"S12.loosen/claim-token/own-project/postgres":           {prSystem, "a claim token holds every permission and loosens a governed setting"},
	"S13.terms-seed/system/own-project/postgres":            {prSystem, "a seed carries no row id or digest"},
	"S13.voice-seed/system/own-project/postgres":            {prSystem, "a seed carries no row id or digest"},
	"L1.keep/tool-token/own-project/local":                  {prAdmit, "the entry point refuses a governed edit its author may not make, where the policy records it as a suggestion"},
	"L1.keep/tool-token/workspace/local":                    {prAdmit, "the entry point refuses a governed edit its author may not make, where the policy records it as a suggestion"},
	"L2.term/tool-token/own-project/local":                  {prAdmit, "the entry point refuses a governed edit its author may not make, where the policy records it as a suggestion"},
	"S11.promote-rule/narrowed-token/workspace/postgres":    {prAdmit, "the MCP endpoint authenticates OAuth bearer tokens only, so an API token's call never reaches admission"},
	"S11.promote-rule/tool-token/workspace/postgres":        {prAdmit, "the MCP endpoint authenticates OAuth bearer tokens only, so an API token's call never reaches admission"},
	"S11.term-add/narrowed-token/workspace/postgres":        {prAdmit, "the MCP endpoint authenticates OAuth bearer tokens only, so an API token's call never reaches admission"},
	"S11.term-add/tool-token/workspace/postgres":            {prAdmit, "the MCP endpoint authenticates OAuth bearer tokens only, so an API token's call never reaches admission"},
	"S12.loosen/narrowed-token/own-project/postgres":        {prGovernance, "recipe settings are a row outside the log with a route check of its own; they have no suggestion form until governance edits are log operations (#4084)"},
	"S12.loosen/translator/own-project/postgres":            {prGovernance, "recipe settings are a row outside the log with a route check of its own; they have no suggestion form until governance edits are log operations (#4084)"},
	"S12.tighten/narrowed-token/own-project/postgres":       {prGovernance, "recipe settings are a row outside the log with a route check of its own; they have no suggestion form until governance edits are log operations (#4084)"},
	"S2.ledger/narrowed-token/another-project/postgres":     {prAdmit, "the commit route needs manage_files for the push's content, which a token scoped to translate lacks, before admission judges the part"},
	"S2.ledger/narrowed-token/own-project/postgres":         {prAdmit, "the commit route needs manage_files for the push's content, which a token scoped to translate lacks, before admission judges the part"},
	"S3.terms/narrowed-token/another-project/postgres":      {prAdmit, "the commit route needs manage_files for the push's content, which a token scoped to translate lacks, before admission judges the part"},
	"S3.terms/narrowed-token/own-project/postgres":          {prAdmit, "the commit route needs manage_files for the push's content, which a token scoped to translate lacks, before admission judges the part"},
	"S3.terms/narrowed-token/workspace/postgres":            {prAdmit, "the commit route needs manage_files for the push's content, which a token scoped to translate lacks, before admission judges the part"},
	"S4.governance/manager/another-project/postgres":        {prGovernance, "the governance document is a row outside the log with a route check of its own; it has no suggestion form until governance edits are log operations (#4084)"},
	"S4.governance/narrowed-token/another-project/postgres": {prGovernance, "the governance document is a row outside the log with a route check of its own; it has no suggestion form until governance edits are log operations (#4084)"},
	"S4.governance/narrowed-token/own-project/postgres":     {prGovernance, "the governance document is a row outside the log with a route check of its own; it has no suggestion form until governance edits are log operations (#4084)"},
	"S4.governance/translator/another-project/postgres":     {prGovernance, "the governance document is a row outside the log with a route check of its own; it has no suggestion form until governance edits are log operations (#4084)"},
	"S4.governance/translator/own-project/postgres":         {prGovernance, "the governance document is a row outside the log with a route check of its own; it has no suggestion form until governance edits are log operations (#4084)"},
}

// matrixGapCeiling is the size of matrixGaps. It only falls
// (TestAdmissionMatrix_GapListOnlyShrinks): raising it lists a failing cell
// instead of fixing it, which is a loosened check.
const matrixGapCeiling = 37
