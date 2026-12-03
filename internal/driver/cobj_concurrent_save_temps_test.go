// Why: independent builds of one package must not read each other's saved
// compiler intermediates, even when their C sources have the same basename.
// What: TestCObj_ConcurrentSaveTempsIsolation checks C objects and their keys.
// How: compile several x.c files serially and in overlapping builds, with
// distinct macros and target formats, and compare each result with its own
// serial control. No target executable is run.

package driver

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"mk/internal/toolchain"
	"mk/internal/types"
)

func TestCObj_ConcurrentSaveTempsIsolation(t *testing.T) {
	tools := needTools(t)
	for _, tc := range []struct {
		name     string
		flags    []string
		cwdTemps bool
	}{
		{name: "plain"},
		{name: "obj", flags: []string{"-save-temps=obj"}},
		{name: "alias-obj", flags: []string{"-save-temps", "--save-temps=obj"}},
		{name: "bare", flags: []string{"-save-temps"}, cwdTemps: true},
		{name: "cwd", flags: []string{"-save-temps=obj", "-save-temps=cwd"}, cwdTemps: true},
		{name: "alias-bare", flags: []string{"--save-temps"}, cwdTemps: true},
		{name: "alias-cwd", flags: []string{"--save-temps=cwd"}, cwdTemps: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const units = 8
			files := map[string]string{"inc/value.h": "#define VALUE 100\n"}
			man := &Manifest{}
			for i := range units {
				p := fmt.Sprintf("c/u%d/x.c", i)
				flags := append([]string{"-I", "inc", "-g"}, tc.flags...)
				man.CSources = append(man.CSources, CSource{Path: p, Flags: flags})
				var src strings.Builder
				src.WriteString("#include <value.h>\n")
				for j := range 32 {
					fmt.Fprintf(&src, "int f%d_%d(void) { return VALUE + BIAS + %d; }\n", i, j, j)
				}
				files[p] = src.String()
			}
			root := writeTree(t, files)
			before := treeFiles(t, root)
			ci := &cImports{root: root, man: man}
			builds := []struct {
				target  types.Target
				release bool
			}{
				{types.X86_64Windows, false},
				{types.X86_64Windows, false},
				{types.X86_64Linux, true},
				{types.X86_64Linux, true},
			}
			if tc.name == "bare" {
				builds[2].target = types.Aarch64Linux
				builds[3].target = types.Aarch64Macos
			}
			compile := func(i int, work string) (cObjRun, error) {
				b := builds[i]
				return compileConcurrentCObjs(tools, ci, work, b.target, b.release, "-DBIAS="+strconv.Itoa(i))
			}
			serial := make([]cObjRun, len(builds))
			work := make([]string, len(builds))
			for i := range builds {
				var err error
				serial[i], err = compile(i, t.TempDir())
				if err != nil {
					t.Fatalf("serial %d (%s): %v", i, builds[i].target.Name, err)
				}
				work[i] = t.TempDir()
			}
			workers := world{sem: make(chan struct{}, len(builds))}
			faults := workers.parallel(len(builds), func(i int) string {
				return "C object build " + strconv.Itoa(i)
			}, func(i int) {
				run, err := compile(i, work[i])
				if err != nil {
					t.Errorf("concurrent %d (%s): %v", i, builds[i].target.Name, err)
					return
				}
				if d := sameRun(serial[i], run); d != "" {
					t.Errorf("concurrent %d (%s): %s", i, builds[i].target.Name, d)
				}
			})
			if len(faults) != 0 {
				t.Fatal(faults[0].Message)
			}
			if tc.cwdTemps {
				checkAdded(t, "concurrent", root, before, saveTemps...)
				checkSaveTemps(t, "concurrent", root)
			} else {
				checkAdded(t, "concurrent", root, before)
			}
		})
	}
}

func compileConcurrentCObjs(tools *toolchain.Tools, ci *cImports, work string, target types.Target, release bool, define string) (cObjRun, error) {
	w := world{cfg: Config{Target: target}, items: types.NewItems(), sem: make(chan struct{}, 2)}
	dir := filepath.Join(work, "c0")
	objs, keys, ds := w.cObjectsOf(context.Background(), ci, dir, tools, nil, target.LLVMTriple, release, work, []string{define})
	if len(ds) != 0 {
		stderr, _ := ds[0].FactValue("stderr")
		return cObjRun{}, fmt.Errorf("%s: %s", ds[0].Message, stderr.Str)
	}
	r := cObjRun{keys: keys}
	for _, o := range objs {
		name := filepath.Base(o)
		dep := filepath.Join(dir, strings.TrimSuffix(name, ".o")+".d")
		if _, err := os.Stat(dep); err != nil {
			return cObjRun{}, err
		}
		b, err := os.ReadFile(o)
		if err != nil {
			return cObjRun{}, err
		}
		r.names, r.bytes = append(r.names, name), append(r.bytes, b)
	}
	return r, nil
}
