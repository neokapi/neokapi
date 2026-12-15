// Package promptcontract holds the prompt contract the translate tools work
// under. It is prompt.TranslateContract in every binary. Only toolstest
// raises it, to stand for a later release in a test.
package promptcontract

import (
	"sync/atomic"

	"github.com/neokapi/neokapi/core/ai/prompt"
)

var current atomic.Int64

func init() { current.Store(int64(prompt.TranslateContract)) }

// Current is the prompt contract new translate tools work under.
func Current() int { return int(current.Load()) }

// Set makes n the current contract and returns what it replaced.
func Set(n int) int { return int(current.Swap(int64(n))) }
