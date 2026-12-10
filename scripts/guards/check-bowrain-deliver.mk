# The nightly hands what it converged to Bowrain with scripts/bowrain-deliver.sh,
# and only the scheduled job runs it, so nothing else on a pull request would
# notice it sending a change outside the owned paths, dropping a removal or
# losing an executable bit. Its self-test builds the delivery from a scratch
# repository. Under a second.
GUARDS += check-bowrain-deliver
GUARD_LANES.check-bowrain-deliver := pre-push ci
check-bowrain-deliver: ## Guard: the nightly's delivery to Bowrain carries exactly the owned changes
	@./scripts/bowrain-deliver.sh --self-test
