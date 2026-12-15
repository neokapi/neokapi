# Keeping the committed tree formatted prevents vp check --fix from changing
# unrelated files during later work. Frontend CI runs it through ci-frontend,
# and each package's `vp check` fails on the same drift, so pre-push runs it
# when a file the formatter owns changes. The root vite.config.ts decides
# which files those are. It needs the installed pnpm workspace, which pre-push
# requires before any check, and reads the whole tree in about a second.
GUARDS += check-fmt-fixed-point
GUARD_LANES.check-fmt-fixed-point := pre-push
GUARD_PATHS.check-fmt-fixed-point = \.([cm]?[tj]sx?|json[c5]?|s?css|less|ya?ml|html|vue|toml)$$ ^vite\.config\.ts$$
check-fmt-fixed-point: ## Guard: the tree is already a fixed point of `vp fmt` (needs `vp install`)
	@vp fmt . --check
