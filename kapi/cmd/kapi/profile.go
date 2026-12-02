package main

import (
	"fmt"
	"io"
	"os"
	"runtime/pprof"
	"runtime/trace"
)

// cpuProfileEnv names a file to write a CPU profile of the whole command to.
// It is a measurement aid for contributors (`go tool pprof bin/kapi <file>`),
// read from the environment so no command grows a flag for it.
const cpuProfileEnv = "KAPI_CPUPROFILE"

// traceEnv names a file to write a runtime execution trace of the whole
// command to (`go tool trace <file>`). A CPU profile shows where the
// processor is busy; the trace also shows where goroutines wait: on channels
// and locks, in system calls, and for a processor to run on.
const traceEnv = "KAPI_TRACE"

// startCPUProfile starts the CPU profile KAPI_CPUPROFILE asks for and the
// execution trace KAPI_TRACE asks for, and returns the function that stops
// both and closes their files. With the variables unset it does nothing; a
// profile or trace that cannot start is reported on stderr and the command
// runs without it.
func startCPUProfile() func() {
	stopCPU := startRecorder(cpuProfileEnv, pprof.StartCPUProfile, pprof.StopCPUProfile)
	stopTrace := startRecorder(traceEnv, trace.Start, trace.Stop)
	return func() {
		stopTrace()
		stopCPU()
	}
}

// startRecorder opens the file the environment variable env names, starts a
// recorder writing to it, and returns the function that stops the recorder
// and closes the file.
func startRecorder(env string, start func(io.Writer) error, stop func()) func() {
	path := os.Getenv(env)
	if path == "" {
		return func() {}
	}
	f, err := os.Create(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", env, err)
		return func() {}
	}
	if err := start(f); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", env, err)
		_ = f.Close()
		return func() {}
	}
	return func() {
		stop()
		_ = f.Close()
	}
}
