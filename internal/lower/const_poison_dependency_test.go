// Why: only a const read the evaluator actually executed can poison it.
// What: TestConstPoisonDependency_ExecutedRead.
// How: an imported test chooses between two failed consts, and two
// initializers read the result, first fresh and then from a slot.

package lower

import (
	"testing"

	"mk/internal/eval"
	"mk/internal/mir"
	"mk/internal/types"
)

type poisonDependencyProgram struct{ *benchProg }

func (poisonDependencyProgram) Const(types.ItemID) eval.Const {
	return eval.Const{Poisoned: true}
}

func TestConstPoisonDependency_ExecutedRead(t *testing.T) {
	w := newWorld(t, false)
	lib := w.add("lib", opt{}, `export const Taken: int = 1
export const Skipped: int = 2

export Pick(): bool {
    return false
}
`)
	main := w.add("main", opt{}, `import lib

const N: int = if lib.Pick() { lib.Skipped } else { lib.Taken }
const Fresh: int = N
const Cached: int = N
`)
	lib.wantClean(t)
	main.wantClean(t)
	p := &benchProg{w: w, bodies: map[types.ItemID]*mir.Body{}}
	p.lowerInto(t, lib)
	p.lowerInto(t, main)
	e := eval.New(eval.Config{Program: poisonDependencyProgram{p}, Types: w.tab, Items: w.items, Consts: w.consts, Interner: w.in})
	n, taken := main.item("N"), lib.item("Taken")
	for _, name := range []string{"Fresh", "Cached"} {
		id := main.item(name)
		r := e.Eval(&types.EvalRequest{What: types.EvalConst, Stage: types.StageBodies, Module: main.id, Item: id})
		if r.Value != types.NoConst || r.Err != nil || e.ConstPoison(id) != n {
			t.Errorf("%s: got value %v, error %v, dependency %v, want only dependency %v", name, r.Value, r.Err, e.ConstPoison(id), n)
		}
		if got := e.ConstPoison(n); got != taken {
			t.Errorf("N: dependency %v, want executed read %v", got, taken)
		}
	}
}
