// Why: saved C intermediates must not leak private paths into the
// object or change what the public flags and side files mean.
// What: TestCObj_SaveTempsDeterministicOutputs, TestCObj_SaveTempsEndOptions
// and TestCObj_SaveTempsReferenceScope pin those contracts.
// How: compare fresh objects and link keys, read the split-DWARF
// reference from the ELF object, and check the reference's scope wording.

package driver

import (
	"bytes"
	"debug/dwarf"
	"debug/elf"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mk/internal/types"
)

func TestCObj_SaveTempsDeterministicOutputs(t *testing.T) {
	tools := needTools(t)
	for _, tc := range []struct {
		name, work      string
		flags           []string
		dwo             dwarf.Attr
		record, newWork bool
		coverage        bool
	}{
		{name: "record-command", work: "work", flags: []string{"-save-temps", "-g", "-grecord-command-line"}, record: true},
		{name: "record-switches", work: "work=dir", flags: []string{"--save-temps=obj", "-g", "-grecord-gcc-switches"}, record: true},
		{name: "record-section", work: "work", flags: []string{"-save-temps", "-frecord-gcc-switches"}, record: true},
		{name: "split-dwarf", work: "work", flags: []string{"-save-temps", "-g", "-gsplit-dwarf"}, dwo: dwarf.AttrDwoName},
		{name: "split-dwarf-4", work: "work=dir", flags: []string{"-save-temps=obj", "-gdwarf-4", "-gsplit-dwarf=split"}, dwo: 0x2130}, // DW_AT_GNU_dwo_name
		{name: "split-dwarf-single", work: "work=dir", flags: []string{"-save-temps=obj", "-g", "-gsplit-dwarf=single"}},
		{name: "equals-workdir", work: "work=dir", flags: []string{"-save-temps=obj", "-g"}, newWork: true},
		{name: "coverage", work: "work", flags: []string{"-save-temps", "--coverage"}, coverage: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeTree(t, map[string]string{"x.c": "int f(void) { return BIAS; }\n"})
			ci := &cImports{root: root, man: &Manifest{CSources: []CSource{{Path: "x.c", Flags: tc.flags}}}}
			work := filepath.Join(t.TempDir(), tc.work)
			compile := func(work string) cObjRun {
				t.Helper()
				got, err := compileConcurrentCObjs(tools, ci, work, types.X86_64Linux, false, "-DBIAS=3")
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			first, second := compile(work), compile(work)
			if d := sameRun(first, second); d != "" {
				t.Errorf("repeated compile: %s (object bytes equal: %v)", d, bytes.Equal(first.bytes[0], second.bytes[0]))
			}
			if tc.record && !bytes.Contains(first.bytes[0], []byte("BIAS=3")) {
				t.Error("object does not record the requested C command line")
			}
			if tc.dwo != 0 {
				checkSaveTempsDwo(t, first.bytes[0], tc.dwo, savedTempSideFile(t, work, ".dwo"))
			}
			if tc.coverage {
				note := savedTempSideFile(t, work, ".gcno")
				data := strings.TrimSuffix(note, ".gcno") + ".gcda"
				if !bytes.Contains(first.bytes[0], []byte(data+"\x00")) {
					t.Errorf("coverage object does not reference %q beside the published notes", data)
				}
			}
			if tc.newWork {
				if d := sameRun(first, compile(filepath.Join(t.TempDir(), tc.work))); d != "" {
					t.Errorf("compile in a second work directory: %s", d)
				}
			}
		})
	}
}

func savedTempSideFile(t *testing.T, root, suffix string) string {
	t.Helper()
	var files []string
	for _, rel := range treeFiles(t, root) {
		if strings.HasSuffix(rel, suffix) {
			files = append(files, rel)
		}
	}
	if len(files) != 1 {
		t.Fatalf("want one %s side file, got %q", suffix, files)
	}
	return filepath.Join(root, filepath.FromSlash(files[0]))
}

func checkSaveTempsDwo(t *testing.T, object []byte, attr dwarf.Attr, want string) {
	t.Helper()
	f, err := elf.NewFile(bytes.NewReader(object))
	if err != nil {
		t.Fatal(err)
	}
	d, err := f.DWARF()
	if err != nil {
		t.Fatal(err)
	}
	entry, err := d.Reader().Next()
	if err != nil || entry == nil {
		t.Fatalf("read DWARF unit: %v, %v", entry, err)
	}
	got, _ := entry.Val(attr).(string)
	if filepath.Clean(got) != want {
		t.Errorf("split DWARF references %q, want %q", got, want)
	}
	side, err := elf.Open(want)
	if err != nil {
		t.Fatal(err)
	}
	defer side.Close()
	if side.Section(".debug_info.dwo") == nil {
		t.Errorf("%s is missing .debug_info.dwo", want)
	}
}

func TestCObj_SaveTempsEndOptions(t *testing.T) {
	tools := needTools(t)
	for _, tc := range []struct {
		name string
		save string
		cwd  bool
	}{
		{name: "bare", save: "-save-temps", cwd: true},
		{name: "alias-obj", save: "--save-temps=obj"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeTree(t, map[string]string{"x.c": "int f(void) { return BIAS; }\n"})
			ci := &cImports{root: root, man: &Manifest{CSources: []CSource{{Path: "x.c", Flags: []string{tc.save, "--"}}}}}
			work := t.TempDir()
			if _, err := compileConcurrentCObjs(tools, ci, work, types.X86_64Windows, false, "-DBIAS=3"); err != nil {
				t.Fatal(err)
			}
			if tc.cwd {
				checkSaveTemps(t, tc.name, root)
				return
			}
			checkSaveTemps(t, tc.name, filepath.Dir(savedTempSideFile(t, work, ".o")))
			checkAdded(t, tc.name, root, []string{"x.c"})
		})
	}
}

func TestCObj_SaveTempsReferenceScope(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join("..", "..", "doc", "reference.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(doc), "\n") {
		if strings.Contains(line, "`-save-temps`") && strings.Contains(line, "privately") &&
			strings.Contains(line, "publishes") && strings.Contains(line, "response or config files are not isolated") {
			return
		}
	}
	t.Error("reference does not distinguish private intermediates from published files or state the response/config-file exclusion")
}
