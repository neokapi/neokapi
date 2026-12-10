// Package gen builds the translation inventory for kapi command and flag help,
// terminal output and kapi-desktop menus. It walks the same command tree as
// the binary so each catalog key matches the lookup at display time.
//
// Run go generate ./cli/i18ngen from the repository root to refresh
// host/i18n/commands.json. Keeping the generator in cli lets the host embed
// the resulting catalogs independently of Cobra.
package gen

//go:generate go run ./cmd ../../host/i18n/commands.json
