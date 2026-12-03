// Why: independent members can build at once, but one command still has one
// worker budget and one ordered stream of reports and build outputs.
// What: RunWorkspaceMembers schedules member sessions using the input plan.
// How: reserve a share of the worker budget per member and report in order.
// Place artifacts after earlier members finish, but let test children run
// as soon as earlier members have finished their compile-time writes.

package driver

import (
	"runtime"
	"slices"
	"sync"

	"mk/internal/source"
)

// RunWorkspaceMembers gives each root a share of cfg.Jobs and waits to
// start it until earlier members that can change its inputs are done.
// finish runs in root order with the member's internal error text, if any.
// With serial, a member finishes before the next one starts.
func RunWorkspaceMembers(cfg Config, roots []string, serial bool, run func(int, Config, WorkspacePlacement), finish func(int, string)) {
	runWorkspaceMembers(cfg, roots, serial, true, run, finish)
}

func runWorkspaceMembers(cfg Config, roots []string, serial, plan bool, run func(int, Config, WorkspacePlacement), finish func(int, string)) {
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
	var turns, compiles *workspaceTurns
	var inputs workspaceInputPlan
	if workers > 1 {
		turns = newWorkspaceTurns(len(roots))
		compiles = newWorkspaceTurns(len(roots))
		if plan {
			inputs = workspaceInputs(cfg, roots)
		}
	}
	runOne := func(i int) string {
		var placement WorkspacePlacement
		if turns != nil {
			placement.ready = turns.ready[i]
			defer turns.release(i)
			placement.compileReady = compiles.ready[i]
			placement.compiled = sync.OnceFunc(func() { compiles.release(i) })
			defer placement.compiled()
			if inputs.manifests != nil {
				placement.manifest = inputs.manifests[i]
			}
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

	runWorkspacePlan(len(roots), workers, inputs.after, runOne, finish)
}

// runWorkspacePlan schedules n members. Every prerequisite in after[i]
// has an index less than i.
func runWorkspacePlan(n, workers int, after [][]int, run func(int) string, finish func(int, string)) {
	type completion struct {
		index int
		fault string
	}
	queue := make(chan int, workers)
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
					results <- completion{i, run(i)}
				}
			})
		}()
	}
	started, finished := make([]bool, n), make([]bool, n)
	faults := make([]string, n)
	inFlight := 0
	complete := func(r completion) {
		inFlight--
		finished[r.index], faults[r.index] = true, r.fault
	}
	for first, next := 0, 0; next < n; {
		// Results, including any that arrived while a report was being
		// written, must affect readiness before an idle worker is reused.
	drain:
		for {
			select {
			case r := <-results:
				complete(r)
			default:
				break drain
			}
		}
		if finished[next] {
			for next < n && finished[next] {
				finish(next, faults[next])
				next++
			}
			continue // reporting can let more results arrive
		}
		// The lowest unfinished member holds a slot or has one reserved.
		// Reserve for the first unstarted member even while it waits on
		// inputs: later members may wait for its placement turn and must
		// never take the last slot it needs. A queued member owns its slot
		// until its result is received, not just until its worker returns.
		if inFlight < workers {
			ready := workspaceReady(first, started, finished, after)
			if ready < n && (ready == first || inFlight < workers-1) {
				inFlight++
				queue <- ready
				started[ready] = true
				for first < n && started[first] {
					first++
				}
				continue
			}
		}
		complete(<-results)
	}
}

// Take the first unstarted member whose inputs are ready.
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

// WorkspacePlacement holds the member's artifact and test start turns.
// The zero value allows both immediately.
type WorkspacePlacement struct {
	ready        <-chan struct{}
	compileReady <-chan struct{}
	compiled     func()
	manifest     *Manifest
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
