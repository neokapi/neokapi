# A translated heading changes a derived anchor, so every section heading in
# the two docs sites carries an explicit id, which each translation keeps.
# Gated on the docs trees and the script itself.
GUARDS += check-heading-ids
GUARD_LANES.check-heading-ids := lint pre-push ci
GUARD_PATHS.check-heading-ids = ^web/docs/ ^bowrain/web/docs/docs/ ^scripts/check-heading-ids\.sh$$
check-heading-ids: ## Guard: every docs section heading (h2 to h6) carries an explicit {#id}
	@./scripts/check-heading-ids.sh --self-test
	@./scripts/check-heading-ids.sh
