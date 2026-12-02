// Why: the standard library guide states each std module's stability level
// twice, in its module index and in its stability table, and the tools take
// the level from moduleClasses; a module added to or moved in that table
// must not leave the guide promising another level.
//
// What: TestStdReadmeStabilityMatchesClasses, which holds doc/std/README.md
// to moduleClasses, and TestStdReadmeStabilityCatchesDrift, which shows the
// comparison reports each kind of drift.
//
// How: readmeClassDrift reads the Library part of the Provisional and
// Experimental rows of section 9 and the trailing level of each section 8
// index row, and compares both ways with moduleClass. Only an entry that is a
// whole backticked module path counts as a module's level: item entries
// (proc.Pty) and qualified ones (std.raw outside std) are item facts that
// moduleClasses does not hold.

package driver

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// readmeModuleEntry is a list entry that names a whole module.
var readmeModuleEntry = regexp.MustCompile("^`(std(?:\\.\\w+)+)`$")

// readmeIndexRow is one row of section 8's module index: the module path,
// linked or not, and its description.
var readmeIndexRow = regexp.MustCompile("^\\| (?:\\[`(std(?:\\.\\w+)+)`\\]\\([^)]*\\)|`(std(?:\\.\\w+)+)`) \\| (.*) \\|$")

// readmeNextPart is where the Library part of a stability row ends: the
// next "Word:" part (". Target:", ". Tools:").
var readmeNextPart = regexp.MustCompile(`\. [A-Z][a-z]+: `)

// readmeSection is the body of the "## <n>." section of a guide, up to the
// next "## " heading.
func readmeSection(text, n string) []string {
	var out []string
	in := false
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "## ") {
			in = strings.HasPrefix(line, "## "+n+". ")
			continue
		}
		if in {
			out = append(out, line)
		}
	}
	return out
}

// readmeClassDrift lists every disagreement between the guide's text and
// moduleClasses (through moduleClass), one line each; nil when they agree.
func readmeClassDrift(text string) []string {
	var drift []string
	classed := []string{ClassProvisional, ClassExperimental}

	// Section 9: the modules each non-Stable row's Library part names.
	table := map[string][]string{}
	rows := map[string]bool{}
	for _, line := range readmeSection(text, "9") {
		for _, c := range classed {
			prefix := "| " + c + " |"
			if !strings.HasPrefix(line, prefix) {
				continue
			}
			rows[c] = true
			cells := strings.Split(strings.TrimSuffix(strings.TrimSpace(line), "|"), "|")
			items := strings.TrimSpace(cells[len(cells)-1])
			_, lib, ok := strings.Cut(items, "Library: ")
			if !ok {
				continue
			}
			if loc := readmeNextPart.FindStringIndex(lib); loc != nil {
				lib = lib[:loc[0]]
			}
			for _, e := range strings.Split(lib, ", ") {
				if m := readmeModuleEntry.FindStringSubmatch(strings.TrimSpace(e)); m != nil {
					table[c] = append(table[c], m[1])
				}
			}
		}
	}
	for _, c := range classed {
		if !rows[c] {
			drift = append(drift, "section 9 has no "+c+" row")
		}
		for _, mod := range table[c] {
			if got, _ := moduleClass(mod); got != c {
				drift = append(drift, "section 9 lists "+mod+" as "+c+"; moduleClasses: "+got)
			}
		}
	}
	for _, e := range moduleClasses {
		if !slices.Contains(table[e.class], e.path) {
			drift = append(drift, "section 9's "+e.class+" row does not list "+e.path+" (moduleClasses: "+e.class+")")
		}
	}

	// Section 8: a row's level is the last comma-separated part of its
	// description's last sentence when that part is a level's name.
	indexed := map[string]bool{}
	for _, line := range readmeSection(text, "8") {
		m := readmeIndexRow.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		mod := m[1] + m[2]
		indexed[mod] = true
		desc := strings.TrimSuffix(strings.TrimSpace(m[3]), ".")
		if i := strings.LastIndex(desc, ". "); i >= 0 {
			desc = desc[i+2:]
		}
		if i := strings.LastIndex(desc, ", "); i >= 0 {
			desc = desc[i+2:]
		}
		said := ClassStable
		if slices.Contains(classed, desc) {
			said = desc
		}
		if want, _ := moduleClass(mod); said != want {
			drift = append(drift, "section 8 gives "+mod+" as "+said+"; moduleClasses: "+want)
		}
	}
	if len(indexed) == 0 {
		drift = append(drift, "section 8 has no module rows")
	}
	for _, e := range moduleClasses {
		if !indexed[e.path] {
			drift = append(drift, "section 8 has no row for "+e.path)
		}
	}
	return drift
}

// TestStdReadmeStabilityMatchesClasses holds doc/std/README.md's levels to
// moduleClasses.
func TestStdReadmeStabilityMatchesClasses(t *testing.T) {
	b, err := os.ReadFile("../../doc/std/README.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range readmeClassDrift(string(b)) {
		t.Error(d)
	}
}

// TestStdReadmeStabilityCatchesDrift plants each kind of disagreement in a
// guide that agrees with moduleClasses and wants it reported.
func TestStdReadmeStabilityCatchesDrift(t *testing.T) {
	var prov, exp []string
	index := []string{"| `std.core` | The prelude |", "| [`std.raw`](raw.md) | Unsafe intrinsics; Provisional outside std |"}
	for _, e := range moduleClasses {
		entry := "`" + e.path + "`"
		if e.class == ClassProvisional {
			prov = append(prov, entry)
		} else {
			exp = append(exp, entry)
		}
		index = append(index, "| ["+entry+"](x.md) | What it is for. "+e.class+" |")
	}
	guide := func(index []string, prov, exp string) string {
		return "# The standard library\n\n## 8. Module index\n\n| Module | What it is for |\n|---|---|\n" +
			strings.Join(index, "\n") + "\n\n## 9. Stability\n\n| Level | May change | Items |\n|---|---|---|\n" +
			"| Stable | Rarely | Library: everything not listed below |\n" +
			"| Provisional | Any minor release | Language: `asm`. Library: " + prov + ", `std.raw` outside std, `proc.Pty` |\n" +
			"| Experimental | Any minor release | Library: " + exp + ". Target: `x86_64-nutshell` |\n\n### Releases before 1.0\n\n- `std.gpu` aside.\n"
	}
	p, e := strings.Join(prov, ", "), strings.Join(exp, ", ")
	if d := readmeClassDrift(guide(index, p, e)); d != nil {
		t.Fatalf("an agreeing guide reports drift: %q", d)
	}
	drop := func(list []string, i int) string {
		return strings.Join(slices.Delete(slices.Clone(list), i, i+1), ", ")
	}
	retag := func(i int, desc string) []string {
		out := slices.Clone(index)
		out[i] = desc
		return out
	}
	planted := []struct {
		name string
		text string
		want string
	}{
		{"Provisional module missing", guide(index, drop(prov, 0), e), "does not list " + strings.Trim(prov[0], "`")},
		{"Experimental module missing", guide(index, p, drop(exp, 0)), "does not list " + strings.Trim(exp[0], "`")},
		{"Stable module listed", guide(index, p+", `std.fs`", e), "lists std.fs as Provisional"},
		{"module in the wrong row", guide(index, p+", "+exp[0], drop(exp, 0)), "lists " + strings.Trim(exp[0], "`") + " as Provisional"},
		{"Experimental row gone", strings.Replace(guide(index, p, e), "| Experimental |", "| Unstable |", 1), "no Experimental row"},
		{"index row loses its level", guide(retag(2, "| [`"+moduleClasses[0].path+"`](x.md) | What it is for |"), p, e), "gives " + moduleClasses[0].path + " as Stable"},
		{"index row names another level", guide(retag(2, "| [`"+moduleClasses[0].path+"`](x.md) | What it is for. Experimental |"), p, e), "gives " + moduleClasses[0].path + " as Experimental"},
		{"index marks a Stable module", guide(retag(0, "| `std.core` | The prelude. Provisional |"), p, e), "gives std.core as Provisional"},
		{"index row gone", guide(slices.Delete(slices.Clone(index), 2, 3), p, e), "no row for " + moduleClasses[0].path},
	}
	for _, c := range planted {
		d := readmeClassDrift(c.text)
		if !slices.ContainsFunc(d, func(s string) bool { return strings.Contains(s, c.want) }) {
			t.Errorf("%s: drift %q, want a line containing %q", c.name, d, c.want)
		}
	}
}
