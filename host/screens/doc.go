// Package screens builds the shapes the Overview, the Reader and Decide render
// (host/screens/screentypes) from a project's context and check results. The
// desktop backend and the Bowrain server both call it. The package imports
// only core/, so a server that cannot import the host root can build them.
//
// The fixtures under packages/project-screens/fixtures are the shapes
// marshalled; TestFixtures fails when one of them differs.
package screens
