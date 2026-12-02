// Why: a section clause keeps its const or var linked whether a body
// reads it or not, so every function such an item's value names must be
// emitted even when no body calls or reads it, by both backends.
//
// What: TestSectionItemsRootTheirFunctions.
//
// How: builds and runs tests/programs/sectionfnroot (lib's functions are
// named only by tab's section consts and section var) under dev, release
// and --backend=native, through runDriverProgram. It checks stdout and exit
// status, that the dev IR defines each named function and the section items
// name them, that the native build emits lib's pack itself, and that two
// cached builds in a row (the second from the front cache) agree.

package driver

import (
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"mk/internal/types"
)

func TestSectionItemsRootTheirFunctions(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", "tests", "programs", "sectionfnroot"))
	if err != nil {
		t.Fatal(err)
	}
	const want = "seed 42\n"
	// The functions lib declares; tab's section items name one instance of each.
	named := []string{"mk.lib.Hook", "mk.lib.Deep", "mk.lib.Slot", "mk.lib.Gen"}

	t.Run("dev", func(t *testing.T) {
		var mu sync.Mutex
		var ll strings.Builder
		cfg := Config{NoCache: true, Profile: types.Dev}
		cfg.TestHooks.OnLL = func(_, text string) {
			mu.Lock()
			ll.WriteString(text)
			mu.Unlock()
		}
		out, status, _ := runDriverProgram(t, root, cfg)
		if status != 0 || out != want {
			t.Fatalf("status=%d out=%q, want 0 / %q", status, out, want)
		}
		ir := ll.String()
		for _, sym := range named {
			def := regexp.MustCompile(`(?m)^define [^\n]*@"?` + regexp.QuoteMeta(sym))
			if !def.MatchString(ir) {
				t.Errorf("no definition of %s in the dev IR", sym)
			}
		}
		// Each section item's global names its function (Nested through
		// its slice's data, so only its section is checked).
		for _, g := range []struct{ item, fn, sec string }{
			{"mk.tab.Direct", "mk.lib.Hook", ".mktabp"},
			{"mk.tab.Generic", "mk.lib.Gen", ".mktabg"},
			{"mk.tab.Cell", "mk.lib.Slot", ".mktabv"},
			{"mk.tab.Nested", "", ".mktabn"},
		} {
			line := regexp.MustCompile(`(?m)^@"?` + regexp.QuoteMeta(g.item) + `"? = [^\n]*`).FindString(ir)
			if line == "" || !strings.Contains(line, `section "`+g.sec+`"`) || g.fn != "" && !strings.Contains(line, "@"+g.fn) {
				t.Errorf("%s: want a global in section %s naming @%s, got %q", g.item, g.sec, g.fn, line)
			}
		}
	})

	t.Run("release", func(t *testing.T) {
		out, status, _ := runDriverProgram(t, root, Config{NoCache: true, Profile: ProfileRelease})
		if status != 0 || out != want {
			t.Fatalf("status=%d out=%q, want 0 / %q", status, out, want)
		}
	})

	t.Run("native", func(t *testing.T) {
		out, status, events := runDriverProgram(t, root, Config{NoCache: true, Profile: types.Dev, Backend: BackendNative})
		if status != 0 || out != want {
			t.Fatalf("status=%d out=%q, want 0 / %q", status, out, want)
		}
		libNative := false
		for _, ev := range events {
			if strings.HasPrefix(ev.First, "lib.") && ev.Native {
				libNative = true
			}
		}
		if !libNative {
			t.Errorf("no pack led by a lib function was emitted natively: %+v", events)
		}
	})

	t.Run("cached", func(t *testing.T) {
		cfg := Config{Profile: types.Dev, CacheDir: t.TempDir()}
		for i := range 2 {
			out, status, _ := runDriverProgram(t, root, cfg)
			if status != 0 || out != want {
				t.Fatalf("build %d: status=%d out=%q, want 0 / %q", i+1, status, out, want)
			}
		}
	})
}
