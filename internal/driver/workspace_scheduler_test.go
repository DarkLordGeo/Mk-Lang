// Why: a ready later member must not use the last worker needed by an
// earlier member that will unblock artifact placement.
// What: barriers for workspace dispatch across a slow output reader.
// How: put a consumer behind a producer and hold reports and completions
// independently while there are more ready members than workers.

package driver

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"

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
	cfg := Config{Target: types.X86_64Windows, Jobs: 8, GenView: true}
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
				RunWorkspaceBuildMembers(cfg, roots, false, func(i int, _ Config, turn WorkspacePlacement) {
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
