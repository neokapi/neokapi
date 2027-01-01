package billing

// The pricing page of the website, the one of the app, and ctrl read prices, credits,
// limits and features from plans.json, and never repeat them. To change a number,
// change plans.go, run `go generate ./billing` in the bowrain module and commit
// the files. plans_gen_test.go fails while a committed file differs from
// plans.go.
//
//go:generate go run ./internal/genplans -out ../web/landing/src/generated/plans.json
//go:generate go run ./internal/genplans -out ../packages/app/src/generated/plans.json
//go:generate go run ./internal/genplans -out ../apps/ctrl/src/generated/plans.json
