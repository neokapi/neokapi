# Ungated: a squash onto a moved main can set any file back. The pull request
# job of the same name runs it in CI with the pull request's text, from a
# checkout with main's history; the repo guards job's shallow checkout has none.
GUARDS += check-main-reverts
GUARD_LANES.check-main-reverts := pre-push
check-main-reverts: ## Guard: the branch sets no file back to what a later main commit replaced
	@./scripts/check-main-reverts.sh --self-test >/dev/null
	@./scripts/check-main-reverts.sh
