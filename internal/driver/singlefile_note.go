// Why: `mk run main.mk` checks that one file and nothing else, even inside a
// package or beside the files it needs, so a name or a module declared next
// to it is unknown there. The error alone does not say why, and a plain typo
// must not draw advice that cannot work.
//
// What: Session.singleFileContextNote, the note that follows an unknown name
// (E0201) or module (E0202) of a single-file check, and the helpers
// declaredBySibling and siblingModuleDir.
//
// How: the note is added only when the file's directory could explain the
// error: an unknown name that a sibling .mk file declares, an unknown module
// when the directory has a pkg.mk (its dependencies are ignored) or the
// module's first segment is a directory of .mk files. `Main` is never such a
// name: another file's Main would make a directory build fail with E0206. The
// advice is `mk check .`, which a library has too, where `mk run .` needs a Main.

package driver

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"mk/internal/diag"
)

// singleFileContextNote is the note for ds, the diagnostics of a single-file
// check, or "" when the directory does not explain them.
func (s *Session) singleFileContextNote(ds []*diag.Diagnostic) string {
	if s.root.kind != rootFile || len(s.cfg.Overlay) > 0 {
		return ""
	}
	inPackage := hasManifest(s.root.dir) || filepath.Base(s.root.dir) == "src" && hasManifest(filepath.Dir(s.root.dir))
	for _, d := range ds {
		// The codes are compared, never constructed: E0201 and E0202 are the
		// checker's and the loader's, so the comparisons are spelled `==`
		// (TestDriverEmitsOnlyItsCodes reads a switch case as a construction).
		switch {
		case d.Code == diag.E0201:
			v, _ := d.FactValue("name")
			if v.Str == "" || v.Str == "Main" || !s.declaredBySibling(v.Str) {
				continue
			}
		case d.Code == diag.E0202:
			v, _ := d.FactValue("module")
			if !inPackage && !s.siblingModuleDir(v.Str) {
				continue
			}
		default:
			continue
		}
		if inPackage {
			return "note: " + s.root.file + " was checked in single-file mode, which ignores pkg.mk and the package's other files; check the package with `mk check .` from its directory"
		}
		return "note: " + s.root.file + " was checked in single-file mode, which ignores the other .mk files of its directory; check the directory with `mk check .`"
	}
	return ""
}

// declaredBySibling reports whether another .mk file of the root's directory
// declares name at the start of a line.
func (s *Session) declaredBySibling(name string) bool {
	re := regexp.MustCompile(`(?m)^(?:export\s+)?(?:(?:struct|enum|error|interface|type|const|var|extern)\s+)*` + regexp.QuoteMeta(name) + `\b`)
	ents, err := os.ReadDir(s.root.dir)
	if err != nil {
		return false
	}
	for _, e := range ents {
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".mk") || e.Name() == s.root.file {
			continue
		}
		if b, err := os.ReadFile(filepath.Join(s.root.dir, e.Name())); err == nil && re.Match(b) {
			return true
		}
	}
	return false
}

// siblingModuleDir reports whether the first segment of module names a
// directory of the root's directory that holds .mk files.
func (s *Session) siblingModuleDir(module string) bool {
	first, _, _ := strings.Cut(module, ".")
	if first == "" || strings.ContainsAny(first, `/\`) {
		return false
	}
	ents, err := os.ReadDir(filepath.Join(s.root.dir, first))
	if err != nil {
		return false
	}
	for _, e := range ents {
		if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".mk") {
			return true
		}
	}
	return false
}
