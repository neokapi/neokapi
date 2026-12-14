// Package screentypes holds the shapes the Overview, the Reader and Decide
// render, as JSON. The desktop backend and the Bowrain server both produce
// them, the API client decodes them, and the views in packages/project-screens
// read nothing else. It imports no store, so a client that only decodes a
// screen links no SQLite. The builders that fill these shapes from a project
// are in host/screens.
//
// The fixtures under packages/project-screens/fixtures are these types
// marshalled; TestFixtures in host/screens fails when one of them differs.
package screentypes
