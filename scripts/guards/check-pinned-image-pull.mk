# The Linux release build pulls its images through this script, and only a
# release runs that job. The self-test runs it with a stand-in for docker.
GUARDS += check-pinned-image-pull
GUARD_LANES.check-pinned-image-pull := pre-push ci
GUARD_PATHS.check-pinned-image-pull = ^scripts/pull-pinned-image\.sh$$ ^scripts/guards/check-pinned-image-pull\.mk$$
check-pinned-image-pull: ## Guard: a pinned release image comes from GitHub's registry first, and by the same digest otherwise
	@./scripts/pull-pinned-image.sh --self-test
