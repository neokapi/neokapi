# The Go updates raise a module to the newest release past the cooldown, never
# down, never to a pre-release, and never past the Go version go.work names.
GUARDS += check-update-go-modules
GUARD_LANES.check-update-go-modules := lint pre-push ci
GUARD_PATHS.check-update-go-modules = ^scripts/update-go-modules\.py$$ ^\.github/workflows/go-updates\.yml$$
check-update-go-modules: ## Guard: how the weekly Go updates choose a version
	@python3 ./scripts/update-go-modules.py --self-test
