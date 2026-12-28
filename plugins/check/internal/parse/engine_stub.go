//go:build !onnx

package parse

import "github.com/neokapi/neokapi/plugins/check/checkproto"

type stubEngine struct{}

// NewEngine returns the stub engine, which parses nothing.
func NewEngine() Engine { return stubEngine{} }

func (stubEngine) Parse(string, string) ([]checkproto.Word, error) { return nil, ErrNoONNX }
func (stubEngine) Loaded(string) bool                              { return false }
func (stubEngine) Close() error                                    { return nil }
