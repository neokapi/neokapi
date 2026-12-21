package venue

// Recipe-owned project settings: values the recipe declares once for the whole
// project and the venue applies to its own runs. A push carries them, and the
// venue applies each one the pusher may set. A setting that tightens what the
// project allows takes effect from any push to the project's default stream; a
// setting that loosens it takes effect only from a pusher who may manage the
// project, and is otherwise held back and reported.
//
// Each value travels resolved, never as the raw recipe text: an unset key is
// sent as its default, so a recipe that removes a setting returns the venue to
// the default rather than leaving the last explicit value in place.
const (
	// SettingConvergePolicy is the recipe's server.converge policy: on-push
	// or manual.
	SettingConvergePolicy = "converge_policy"

	// SettingTranslateAfter is the recipe's defaults.translate_after level:
	// written, established or none.
	SettingTranslateAfter = "translate_after"

	// SettingTermRules is the term rules the recipe declares under
	// `term_rules:` (profile.RecipeTermRules), in their encoded form, "" when
	// it declares none. The venue holds its terms gate and its drafts to them
	// beside the workspace's terms, as kapi does. A push that keeps every rule
	// the venue holds tightens the setting; one that drops or changes a rule
	// loosens it.
	SettingTermRules = "term_rules"

	// SettingFrozenLanguages is the recipe's defaults.frozen_languages: the
	// languages the venue still publishes but never drafts, normalized,
	// sorted and joined with commas, "" when the recipe declares none.
	SettingFrozenLanguages = "frozen_languages"

	// SettingTargetLanguages is the recipe's defaults.target_languages: the
	// languages the venue drafts, normalized and joined with commas in the
	// recipe's order. "" when the recipe declares none, which leaves the
	// venue's own list in force.
	SettingTargetLanguages = "target_languages"
)

// ProjectSettings maps a recipe-owned setting key to its resolved value.
type ProjectSettings map[string]string
