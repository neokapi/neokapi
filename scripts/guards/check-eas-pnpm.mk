GUARDS += check-eas-pnpm
GUARD_LANES.check-eas-pnpm := lint pre-push ci
check-eas-pnpm: ## Guard: every EAS build profile of the mobile app installs the pnpm package.json pins
	@./scripts/check-eas-pnpm.sh --self-test
	@./scripts/check-eas-pnpm.sh
