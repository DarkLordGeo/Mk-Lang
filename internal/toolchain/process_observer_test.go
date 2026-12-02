// Why: a process observer must not turn a finished tool failure into a
// cancellation.
// What: TestProcessObserver_PreservesExitStatus.
// How: run the same failing child with and without an observer that
// cancels the context after the wait.

package toolchain

import (
	"context"
	"errors"
	"io"
	"os"
	"testing"
)

func TestProcessObserver_PreservesExitStatus(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-test.run=^TestHelperProcess$", "--", "fail"}
	for _, runner := range []struct {
		name string
		run  func(context.Context, *Tools) ([]byte, error)
	}{
		{"buffered", func(ctx context.Context, tl *Tools) ([]byte, error) {
			_, stderr, err := tl.RunClang(ctx, args, "")
			return stderr, err
		}},
		{"streaming", func(ctx context.Context, tl *Tools) ([]byte, error) {
			return tl.StreamClang(ctx, args, "", func(r io.Reader) error {
				_, err := io.Copy(io.Discard, r)
				return err
			})
		}},
	} {
		for _, tc := range []struct {
			name    string
			observe bool
		}{
			{"plain", false},
			{"observer-cancels", true},
		} {
			t.Run(runner.name+"/"+tc.name, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				tl := &Tools{Clang: self}
				n := 0
				if tc.observe {
					tl = tl.WithProcessObserver(func(tool, class string) {
						if tool != NameClang || class != processCImport {
							t.Errorf("process event = %s/%s, want clang/cimport", tool, class)
						}
						n++
						cancel()
					})
				}
				stderr, err := runner.run(ctx, tl)
				if tc.observe && (n != 1 || ctx.Err() != context.Canceled) {
					t.Errorf("observer calls = %d, context error = %v, want one call and cancellation", n, ctx.Err())
				}
				var te *ToolError
				if !errors.As(err, &te) {
					t.Fatalf("error = %v, want *ToolError", err)
				}
				if te.ExitCode != 5 || te.Cancelled || te.Signal != "" || errors.Is(err, context.Canceled) {
					t.Errorf("exit = %d, cancelled = %t, signal = %q, error = %v, want exit 5 with no cancellation or signal", te.ExitCode, te.Cancelled, te.Signal, err)
				}
				if got := string(stderr); got != "helper failed\n" || te.Stderr != got {
					t.Errorf("returned stderr = %q, ToolError.Stderr = %q, want helper failure output", got, te.Stderr)
				}
			})
		}
	}
}
