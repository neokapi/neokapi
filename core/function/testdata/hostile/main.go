// Command hostile is a test module that misbehaves on request. The config key
// "mode" picks the behaviour; the host's tests check that each one ends in
// the limit, error or output it should.
package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/function/sdk"
	contentv1 "github.com/neokapi/neokapi/core/proto/content/v1"
	functionv1 "github.com/neokapi/neokapi/core/proto/function/v1"
)

func init() { sdk.HandleCheck(check) }

func main() {}

var sink [][]byte

func check(ctx *sdk.Context, req *sdk.CheckRequest) error {
	switch ctx.Config["mode"] {
	case "loop":
		n := 0
		for {
			n++
		}
	case "alloc":
		for {
			sink = append(sink, make([]byte, 1<<20))
		}
	case "big":
		return report(ctx, req, func(b *contentv1.ContentBlock) *functionv1.Finding {
			return &functionv1.Finding{BlockId: b.GetId(), Message: strings.Repeat("x", 1<<20)}
		})
	case "logflood":
		// Over the host call limit of the call-limit test, and about 60
		// times the log cap of the log test, in a few thousand calls.
		for i := range 5_000 {
			ctx.Logf("line %d", i)
		}
	case "stdout":
		fmt.Println("to stdout")
		fmt.Fprintln(os.Stderr, "to stderr")
	case "panic":
		panic("on purpose")
	case "exit":
		os.Exit(3)
	case "error":
		return errors.New("cannot work today")
	case "stray":
		return ctx.Report(&functionv1.Finding{BlockId: "not-in-the-stream", Message: "stray"})
	case "ahead":
		// Reports on the second block while only the first has arrived.
		for b, err := range req.Blocks() {
			if err != nil {
				return err
			}
			if err := ctx.Report(&functionv1.Finding{BlockId: "b2", Message: "early " + b.GetId()}); err != nil {
				return err
			}
			// Flush now, before the next batch is fetched.
			return nil
		}
	case "findingflood", "findingfat":
		// Reports on the first block without end.
		msg := "x"
		if ctx.Config["mode"] == "findingfat" {
			msg = strings.Repeat("x", 4<<10)
		}
		for b, err := range req.Blocks() {
			if err != nil {
				return err
			}
			for {
				if err := ctx.Report(&functionv1.Finding{BlockId: b.GetId(), Message: msg}); err != nil {
					return err
				}
			}
		}
	case "blobmany":
		for {
			if _, err := ctx.CreateBlob("text/plain"); err != nil {
				return err
			}
		}
	case "echo":
		return report(ctx, req, func(b *contentv1.ContentBlock) *functionv1.Finding {
			return &functionv1.Finding{BlockId: b.GetId(), Message: b.GetName()}
		})
	case "count":
		// Reads every block and keeps none, then reports how many it saw.
		n, bytes, last := 0, 0, ""
		for b, err := range req.Blocks() {
			if err != nil {
				return err
			}
			n++
			bytes += len(b.GetName())
			last = b.GetId()
		}
		return ctx.Report(&functionv1.Finding{BlockId: last, Message: strconv.Itoa(n) + " " + strconv.Itoa(bytes)})
	case "hoard":
		// Keeps every block it reads, as a function that does not stream would.
		var kept []*contentv1.ContentBlock
		for b, err := range req.Blocks() {
			if err != nil {
				return err
			}
			kept = append(kept, b)
		}
		ctx.Logf("kept %d", len(kept))
	case "blobcopy":
		in, ok := ctx.Input("in")
		if !ok {
			return errors.New("no input named in")
		}
		out, err := ctx.CreateBlob("text/plain")
		if err != nil {
			return err
		}
		r := bufio.NewReaderSize(in, 32<<10)
		buf := make([]byte, 32<<10)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				if _, werr := out.Write(bytes.ToUpper(buf[:n])); werr != nil {
					return werr
				}
			}
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
		}
		if err := out.Close(); err != nil {
			return err
		}
		return ctx.EmitBlob("out", out)
	case "blobflood":
		out, err := ctx.CreateBlob("application/octet-stream")
		if err != nil {
			return err
		}
		chunk := make([]byte, 64<<10)
		for {
			if _, err := out.Write(chunk); err != nil {
				return err
			}
		}
	}
	return nil
}

func report(ctx *sdk.Context, req *sdk.CheckRequest, f func(*contentv1.ContentBlock) *functionv1.Finding) error {
	for b, err := range req.Blocks() {
		if err != nil {
			return err
		}
		if err := ctx.Report(f(b)); err != nil {
			return err
		}
	}
	return nil
}
