// Package registry connects format and tool names to their factories and schemas.
//
// [FormatRegistry] selects document readers and writers by name. It can detect
// a format from a file and load plugin formats on a lookup miss.
//
// [ToolRegistry] builds tools from step configurations. Hosts can register a
// [ConfigPreprocessor] to resolve credentials before construction.
package registry
