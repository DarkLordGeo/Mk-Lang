// Why: independent members can build at once, but one command still has one
// worker budget and one ordered stream of reports and build outputs.
// What: RunWorkspaceMembers schedules member sessions and gives each one a
// WorkspacePlacement turn.
// How: reserve a share of the worker budget per member, fill indexed slots,
// and let members place outputs only after all earlier members have finished.

package driver

import (
	"runtime"
	"slices"
	"sync"

	"mk/internal/source"
)

// RunWorkspaceMembers runs each root with an equal share of cfg.Jobs.
// finish is called in root order and receives the member's internal error
// text, if any. With serial, a member finishes before the next one starts.
func RunWorkspaceMembers(cfg Config, roots []string, serial bool, run func(int, Config, WorkspacePlacement), finish func(int, string)) {
	runWorkspaceMembers(cfg, roots, serial, false, run, finish)
}

// RunWorkspaceBuildMembers runs builds with default destinations. Before
// starting a member it waits for earlier builds that can change its inputs.
func RunWorkspaceBuildMembers(cfg Config, roots []string, serial bool, run func(int, Config, WorkspacePlacement), finish func(int, string)) {
	runWorkspaceMembers(cfg, roots, serial, true, run, finish)
}

func runWorkspaceMembers(cfg Config, roots []string, serial, build bool, run func(int, Config, WorkspacePlacement), finish func(int, string)) {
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
	var turns *workspaceTurns
	if workers > 1 {
		turns = newWorkspaceTurns(len(roots))
	}
	runOne := func(i int) string {
		var placement WorkspacePlacement
		if turns != nil {
			placement.ready = turns.ready[i]
			defer turns.release(i)
		}
		if ie := source.Guard("workspace member "+roots[i], source.Span{}, func() {
			member := cfg
			member.Root = roots[i]
			member.ExtraObjects = slices.Clone(cfg.ExtraObjects)
			run(i, member, placement)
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

	var after [][]int
	if build {
		after = workspaceBuildOrder(cfg, roots)
	}
	type completion struct {
		index int
		fault string
	}
	queue := make(chan int)
	results := make(chan completion, workers)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer close(queue)
	for range workers {
		wg.Add(1)
		go func() {
			source.Guard("workspace worker", source.Span{}, func() {
				defer wg.Done()
				for i := range queue {
					results <- completion{i, runOne(i)}
				}
			})
		}()
	}
	started, finished := make([]bool, len(roots)), make([]bool, len(roots))
	faults := make([]string, len(roots))
	for first, next := 0, 0; next < len(roots); {
		ready := workspaceReady(first, started, finished, after)
		send := queue
		if ready == len(roots) {
			send = nil // no unstarted member is ready
		}
		select {
		case send <- ready:
			started[ready] = true
			for first < len(roots) && started[first] {
				first++
			}
		case r := <-results:
			finished[r.index], faults[r.index] = true, r.fault
			for next < len(roots) && finished[next] {
				finish(next, faults[next])
				next++
			}
		}
	}
}

// Take the first ready member. A blocked member does not use a worker
// slot, and later members cannot starve an earlier ready placement turn.
func workspaceReady(next int, started, finished []bool, after [][]int) int {
	for i := next; i < len(started); i++ {
		if started[i] {
			continue
		}
		ready := true
		if after != nil {
			for _, prev := range after[i] {
				if !finished[prev] {
					ready = false
					break
				}
			}
		}
		if ready {
			return i
		}
	}
	return len(started)
}

// WorkspacePlacement is the turn assigned to a member for its build outputs.
// The zero value allows placement immediately.
type WorkspacePlacement struct {
	ready <-chan struct{}
}

func (p WorkspacePlacement) wait() {
	if p.ready != nil {
		<-p.ready
	}
}

type workspaceTurns struct {
	ready    []chan struct{}
	mu       sync.Mutex
	finished []bool
	next     int
}

func newWorkspaceTurns(n int) *workspaceTurns {
	t := &workspaceTurns{ready: make([]chan struct{}, n), finished: make([]bool, n)}
	for i := range t.ready {
		t.ready[i] = make(chan struct{})
	}
	close(t.ready[0])
	return t
}

// A member can finish without placing anything. Its return never waits, and
// only a completed prefix can open the next turn.
func (t *workspaceTurns) release(i int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.finished[i] = true
	for t.next < len(t.finished) && t.finished[t.next] {
		t.next++
		if t.next < len(t.ready) {
			close(t.ready[t.next])
		}
	}
}
