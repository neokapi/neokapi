// Package usagenames writes the names that usage data may contain
// (host/telemetry/names.json): the commands and options of kapi, its built-in
// formats, flows and MCP tools, and the commands and MCP tools of our own
// plugins. It walks the same registries and command tree as the binary. A test
// compares the file with them, so a new command fails the test until the file
// has it.
//
// Run go generate ./usagenames in the kapi module, or make telemetry-names, to
// write the file again.
package usagenames

//go:generate go run ./cmd ../..
