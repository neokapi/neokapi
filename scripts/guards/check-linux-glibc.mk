GUARDS += check-linux-glibc
GUARD_LANES.check-linux-glibc := lint pre-push ci
GUARD_PATHS.check-linux-glibc = ^scripts/(check-linux-glibc|build-linux-cli)\.sh$$ ^packaging/nfpm\.yaml$$ ^\.github/workflows/release\.yml$$
check-linux-glibc: ## Guard: the Linux CLI packages and ELF version check agree on the glibc minimum
	@./scripts/check-linux-glibc.sh --self-test
