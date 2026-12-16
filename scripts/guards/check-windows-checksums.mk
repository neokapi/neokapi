# Signing the Windows CLI zips replaces assets the release workflow already
# listed in checksums.txt. The self-test checks that a stale line is replaced
# rather than kept, so setup-kapi's checksum verification passes on Windows.
GUARDS += check-windows-checksums
GUARD_LANES.check-windows-checksums := lint pre-push ci
GUARD_PATHS.check-windows-checksums = ^scripts/publish-windows-signed\.sh$$ ^scripts/guards/check-windows-checksums\.mk$$
check-windows-checksums: ## Guard: signing the Windows zips replaces their stale lines in checksums.txt
	@./scripts/publish-windows-signed.sh --self-test
