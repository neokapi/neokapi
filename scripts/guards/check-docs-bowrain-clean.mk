GUARDS += check-docs-bowrain-clean
GUARD_LANES.check-docs-bowrain-clean := pre-push ci
check-docs-bowrain-clean: ## Guard: the neokapi docs name bowrain on the front page and the team page, and nowhere else
	@./scripts/check-docs-bowrain-clean.sh --self-test
	@./scripts/check-docs-bowrain-clean.sh
