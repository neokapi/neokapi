GUARDS += check-ci-health
GUARD_LANES.check-ci-health := lint ci
check-ci-health: ## Guard: the main CI tracker clears a failure only when its own workflow passes again
	@python3 ./scripts/ci-health.py --self-test
