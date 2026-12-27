# The script moves the branch the live documentation is built from, with a
# forced push when the branch has fixes of its own. It runs only on a final
# release, so its self-test drives real moves against scratch repositories,
# among them each kind of change that must stop it.
GUARDS += check-docs-stable-move
GUARD_LANES.check-docs-stable-move := pre-push ci
GUARD_PATHS.check-docs-stable-move = ^scripts/move-docs-stable\.py$$ ^\.github/workflows/release-docs\.yml$$ ^scripts/guards/check-docs-stable-move\.mk$$
check-docs-stable-move: ## Guard: a release moves docs/stable only when the tag has every change of the branch
	@python3 ./scripts/move-docs-stable.py --self-test
