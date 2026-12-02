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
