// Why: a ready later member must not use the last worker needed by an
// earlier member that will unblock artifact placement.
// What: barriers and schedule stress for workspace dispatch.
// How: hold reports and completions independently, then exercise varied
// acyclic plans with a virtual clock.

package driver

import (
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"mk/internal/types"
)

func TestWorkspaceMemberJobs_SlowFinish(t *testing.T) {
	// Four workers, with four independent members after the consumer.
	names := []string{"early", "producer", "consumer", "taila", "tailb", "tailc", "taild"}
	files := map[string]string{
		"pkg.mk": "const Package = pkg.Package(\n    name: \"workspace\",\n    members: [\"early\", \"producer\", \"consumer\", \"taila\", \"tailb\", \"tailc\", \"taild\"],\n)\n",
	}
	for _, name := range names {
		files[name+"/pkg.mk"] = fmt.Sprintf("const Package = pkg.Package(\n    name: %q,\n    bins: [pkg.Bin(name: %q, root: \".\")],\n)\n", name, name)
		files[name+"/main.mk"] = "export Main(sys: &System): int {\n    return 0\n}\n"
	}
	ws := writeTree(t, files)
	roots := make([]string, len(names))
	for i, name := range names {
		roots[i] = filepath.Join(ws, name)
	}
	t.Chdir(roots[2])
	t.Setenv("LIB", "")
	cfg := Config{Target: types.X86_64Windows, Jobs: 8, GenView: true, LLVMDir: workspaceScheduleLLVMDir(t)}
	after := workspaceBuildOrder(cfg, roots)
	for i, deps := range after {
		var want []int
		if i == 2 {
			want = []int{0, 1}
		}
		if !slices.Equal(deps, want) {
			t.Fatalf("%s waits for %v, want %v", names[i], deps, want)
		}
	}

	run := func(t *testing.T, producerFinishesDuringReport bool) {
		synctest.Test(t, func(t *testing.T) {
			producer, report, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			producerStarted := make(chan struct{})
			started := make([]bool, len(roots))
			placed := make(chan int, len(roots))
			var reported []int
			go func() {
				defer close(done)
				RunWorkspaceMembers(cfg, roots, false, func(i int, _ Config, turn WorkspacePlacement) {
					started[i] = true
					switch i {
					case 0:
						<-producerStarted
					case 1:
						close(producerStarted)
						<-producer
					}
					turn.wait()
					placed <- i
				}, func(i int, fault string) {
					if fault != "" {
						t.Errorf("member %d: %s", i, fault)
					}
					if i == 0 {
						<-report
					}
					reported = append(reported, i)
				})
			}()
			synctest.Wait()
			if !started[0] || !started[1] || len(reported) != 0 {
				t.Errorf("report did not hold dispatch: started %v, reported %v", started, reported)
			}
			if producerFinishesDuringReport {
				close(producer)
				synctest.Wait() // the producer completes while finish(0) is held
				close(report)
			} else {
				close(report)
				synctest.Wait()
				running := 1 // producer
				for _, yes := range started[3:] {
					if yes {
						running++
					}
				}
				if running >= 4 {
					t.Errorf("all four workers occupied with consumer unstarted: %v", started)
				}
				close(producer)
			}
			<-done
			for i := range roots {
				if got := <-placed; got != i || reported[i] != i {
					t.Fatalf("member %d: placement %d, reports %v", i, got, reported)
				}
			}
		})
	}
	t.Run("reserved slot", func(t *testing.T) { run(t, false) })
	t.Run("completion during report", func(t *testing.T) {
		for range 32 {
			run(t, true)
		}
	})
}

func TestWorkspaceMemberJobs_StressSchedules(t *testing.T) {
	rng := rand.New(rand.NewPCG(79, 23))
	for trial := range 320 {
		workers := 1 + trial%8
		n := workers + 1 + rng.IntN(12)
		after := make([][]int, n)
		durations, reports := make([]time.Duration, n), make([]time.Duration, n)
		skipPlacement := make([]bool, n)
		var wantPlacements, wantReports []int
		density := rng.IntN(5)
		for i := range n {
			for prev := range i {
				if rng.IntN(6) < density {
					after[i] = append(after[i], prev)
				}
			}
			durations[i] = time.Duration(rng.IntN(8)) * time.Millisecond
			reports[i] = time.Duration(rng.IntN(8)) * time.Millisecond
			skipPlacement[i] = rng.IntN(5) == 0
			if !skipPlacement[i] {
				wantPlacements = append(wantPlacements, i)
			}
			wantReports = append(wantReports, i)
		}
		t.Run(fmt.Sprintf("plan%03d-workers%d", trial, workers), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				turns := newWorkspaceTurns(n)
				placed := make(chan int, n)
				completed := make([]atomic.Bool, n)
				var reported []int
				var active atomic.Int32
				runWorkspacePlan(n, workers, after, func(i int) string {
					if running := active.Add(1); int(running) > workers {
						t.Errorf("%d members active with %d workers", running, workers)
					}
					defer func() {
						active.Add(-1)
						completed[i].Store(true)
						turns.release(i)
					}()
					for _, prev := range after[i] {
						if !completed[prev].Load() {
							t.Errorf("member %d started before prerequisite %d finished", i, prev)
						}
					}
					time.Sleep(durations[i])
					if !skipPlacement[i] {
						(WorkspacePlacement{ready: turns.ready[i]}).wait()
						placed <- i
					}
					return ""
				}, func(i int, _ string) {
					time.Sleep(reports[i])
					reported = append(reported, i)
				})
				close(placed)
				var got []int
				for i := range placed {
					got = append(got, i)
				}
				if !slices.Equal(got, wantPlacements) || !slices.Equal(reported, wantReports) {
					t.Errorf("placements %v, want %v; reports %v, want %v", got, wantPlacements, reported, wantReports)
				}
			})
		})
	}
}

func TestWorkspaceMemberJobs_CompileTurn(t *testing.T) {
	for _, earlyExit := range []bool{false, true} {
		t.Run(fmt.Sprintf("early exit %t", earlyExit), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				write, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
				laterCompiled, laterRun := make(chan struct{}), make(chan struct{})
				go func() {
					defer close(done)
					runWorkspaceMembers(Config{Jobs: 4}, []string{"producer", "reader"}, false, false,
						func(i int, _ Config, turn WorkspacePlacement) {
							if i == 0 {
								<-write
								if !earlyExit {
									turn.compiled()
									<-release
								}
								return
							}
							turn.compiled()
							close(laterCompiled)
							<-turn.compileReady
							close(laterRun)
						}, func(_ int, fault string) {
							if fault != "" {
								t.Error(fault)
							}
						})
				}()
				synctest.Wait()
				select {
				case <-laterCompiled:
				default:
					t.Error("the reader could not compile while the producer was held")
				}
				select {
				case <-laterRun:
					t.Error("the reader ran before the producer finished writing")
				default:
				}
				close(write)
				<-laterRun
				close(release)
				<-done
			})
		})
	}
}
