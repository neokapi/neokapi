# Ungated: an unscoped project listing reads every tenant's projects on each
# request, and a missed filter shows one workspace another's projects. Under
# a second.
GUARDS += check-unscoped-project-list
GUARD_LANES.check-unscoped-project-list := lint pre-push ci
check-unscoped-project-list: ## Guard: Bowrain lists one workspace's projects; only named platform-wide callers list every project
	@./scripts/check-unscoped-project-list.sh --self-test
	@./scripts/check-unscoped-project-list.sh
