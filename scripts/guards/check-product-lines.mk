# packaging/product-lines.json holds one approved line for each product. A
# manifest, an installer's metadata or a page title cannot read that file, so
# each holds a copy, and this compares the copies with it.
GUARDS += check-product-lines
GUARD_LANES.check-product-lines := lint pre-push ci
check-product-lines: ## Guard: a manifest or title that says what a product is uses its line in packaging/product-lines.json
	@python3 ./scripts/check-product-lines.py --self-test
	@python3 ./scripts/check-product-lines.py
