# Ungated: a COLLATE cast on a block-key column turns an index probe into a
# sequential scan per joined row (three casts in the review deck joins made
# its query eight times slower on prod). Under a second.
GUARDS += check-block-key-collate
GUARD_LANES.check-block-key-collate := lint pre-push ci
check-block-key-collate: ## Guard: Bowrain SQL puts no COLLATE cast on a block-key column
	@./scripts/check-block-key-collate.sh --self-test
	@./scripts/check-block-key-collate.sh
