# Ungated: the check is about which paths a change touches, so it runs on
# every pre-push and every pull request. On a pull request it diffs the merge
# commit against its first parent and reads the description through the API
# (ARCHITECTURE_DOCS_TOKEN in the Repo guards job). On a push to main it
# validates the map only. About a second.
GUARDS += check-architecture-docs
GUARD_LANES.check-architecture-docs := pre-push ci
check-architecture-docs: ## Guard: a change to an architecture contract updates its AD, or says why not
	@python3 ./scripts/check-architecture-docs.py --self-test >/dev/null
	@python3 ./scripts/check-architecture-docs.py
