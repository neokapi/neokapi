// Package toolstest holds test helpers for the AI tools. No production code
// imports it.
package toolstest

import "github.com/neokapi/neokapi/core/ai/internal/promptcontract"

// RaisePromptContract makes new translate tools work under prompt contract
// n, as a later release would, until the test ends. A test that needs an AI
// translation made with an older prompt makes it first, then raises the
// contract.
func RaisePromptContract(t interface{ Cleanup(func()) }, n int) {
	was := promptcontract.Set(n)
	t.Cleanup(func() { promptcontract.Set(was) })
}
