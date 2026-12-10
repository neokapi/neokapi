// Package i18n embeds the translated catalogs for kapi help, terminal output
// and kapi-desktop menus. Resolve combines them with the framework catalog
// for the active locale.
//
// The cli/i18ngen package generates commands.json from the command tree and
// the output and menu labels. The repository recipe uses the JSON key paths
// as translation keys. Run make i18n-catalogs to compile the translated JSON
// in catalogs/ into the gettext files embedded by this package.
package i18n
