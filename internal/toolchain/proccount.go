// Why: a cached tool result and a child process that actually ran are
// different costs, even when the build produces the same bytes.
// What: the process observer and classes for tool invocations.
// How: keep the observer on a toolchain value and notify it at a launch
// boundary, outside discovery and build cache keys.

package toolchain

import "context"

const (
	processCompile     = "compile"
	processThinBackend = "thin-backend"
	processIndexLink   = "index-link"
	processFinalLink   = "final-link"
	processProbe       = "probe"
	processCImport     = "cimport"
	processOther       = "other"
)

type processObserver struct {
	hook func(tool, class string)
}

func newProcessObserver(hook func(tool, class string)) *processObserver {
	if hook == nil {
		return nil
	}
	return &processObserver{hook: hook}
}

// WithProcessObserver returns a copy of the resolved tools with the given
// observer. It shares the tool paths and caches, not the choice of observer.
func (t *Tools) WithProcessObserver(hook func(tool, class string)) *Tools {
	c := *t
	c.onProcess = newProcessObserver(hook)
	return &c
}

// VersionOutput reads clang's version line, observing a process only if the
// version is not already cached. It is the default Discover VersionLine and
// can be wrapped by a caller with its own cache.
func (o Options) VersionOutput(clang string) (string, error) {
	return clangVersionLine(clang, processEvent{hook: o.OnProcess, class: processProbe})
}

type processEvent struct {
	hook  func(tool, class string)
	class string
}

func (t *Tools) process(class string) processEvent {
	if t.onProcess == nil {
		return processEvent{}
	}
	return processEvent{hook: t.onProcess.hook, class: class}
}

func (e processEvent) note(tool string) {
	if e.hook != nil {
		e.hook(tool, e.class)
	}
}

func (e processEvent) run(ctx context.Context, tool, path string, args []string, dir string) ([]byte, error) {
	out, _, err := e.runBoth(ctx, tool, path, args, dir)
	return out, err
}
