// Package guardrails is the shared library behind the guardrails, path-access and
// permission-gate extensions: config loading and scope merge, glob matching, bash path
// extraction, command danger classification, the permission gate, the path-access gate
// and the delegation board.
//
// The library lives in library/ so it is never an ancestor module of an extension
// directory: PiG resolves a Go extension by the nearest module above it, and an ancestor
// module would make it scan the extension as a package of the library.
package guardrails
