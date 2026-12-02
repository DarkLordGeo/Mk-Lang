// Why: independent members can build at once, but one command still has one
// worker budget and one ordered stream of reports and build outputs.
// What: RunWorkspaceMembers schedules member sessions, and
// PublishWorkspaceBuild places a member's staged outputs.
// How: reserve a share of the worker budget per member, fill indexed slots,
// and let the caller finish the slots in order.

package driver

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"mk/internal/diag"
	"mk/internal/source"
)

// RunWorkspaceMembers runs each root with an equal share of cfg.Jobs.
// finish is called in root order and receives the member's internal error
// text, if any. With serial, a member finishes before the next one starts.
func RunWorkspaceMembers(cfg Config, roots []string, serial bool, run func(int, Config), finish func(int, string)) {
	if len(roots) == 0 {
		return
	}
	jobs := cfg.Jobs
	if jobs <= 0 {
		jobs = runtime.NumCPU()
	}
	workers := min(len(roots), max(1, jobs/2))
	if serial {
		workers = 1
	}
	cfg.Jobs = jobs / workers
	runOne := func(i int) string {
		if ie := source.Guard("workspace member "+roots[i], source.Span{}, func() {
			member := cfg
			member.Root = roots[i]
			member.ExtraObjects = slices.Clone(cfg.ExtraObjects)
			run(i, member)
		}); ie != nil {
			return ie.String()
		}
		return ""
	}
	if workers == 1 {
		for i := range roots {
			finish(i, runOne(i))
		}
		return
	}

	queue := make(chan int, len(roots))
	done := make([]chan string, len(roots))
	for i := range roots {
		done[i] = make(chan string, 1)
		queue <- i
	}
	close(queue)
	var wg sync.WaitGroup
	defer wg.Wait()
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			source.Guard("workspace worker", source.Span{}, func() {
				for i := range queue {
					done[i] <- runOne(i)
				}
			})
		}()
	}
	for i := range roots {
		finish(i, <-done[i])
	}
}

// PublishWorkspaceBuild moves a member's executables, libraries and
// sidecars into the invocation directory. Do this even after a build error:
// another bin of the same member may have built successfully.
func PublishWorkspaceBuild(r Result, stage string, paths []string, maxDiags int) Result {
	entries, err := os.ReadDir(stage)
	var faults []*diag.Diagnostic
	if err != nil {
		faults = append(faults, diag.Toolchain("fs", "read workspace outputs", pathErrText(err), "cannot read the member's build outputs"))
	}
	for _, entry := range entries {
		name := entry.Name()
		src := filepath.Join(stage, name)
		// As with copyDLLs, do not replace a DLL copied beside an
		// executable if the destination already holds the same bytes.
		if strings.EqualFold(filepath.Ext(name), ".dll") && !slices.Contains(paths, src) {
			want, err := os.ReadFile(src)
			have, readErr := os.ReadFile(name)
			if err == nil && readErr == nil && bytes.Equal(want, have) {
				continue
			}
		}
		if _, ds := placeExe(src, name); len(ds) > 0 {
			faults = append(faults, ds...)
		}
	}
	if len(faults) > 0 {
		for _, d := range r.Report.Diags {
			faults = append(faults, d.Diag)
		}
		rep := diag.Order(faults, r.Sources, maxDiags)
		if rep.Phase == r.Report.Phase {
			rep.Omitted += r.Report.Omitted
		}
		r.Report = rep
	}
	return r
}
