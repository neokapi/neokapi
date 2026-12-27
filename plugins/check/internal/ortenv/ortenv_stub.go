//go:build !onnx

package ortenv

// Close does nothing in the default build, which links no onnxruntime.
func Close() error { return nil }
