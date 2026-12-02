// Why: the system views mk embeds are bindings the importer wrote when they
// were generated, so an opaque record's getter in them is safe code's way
// into bytes it writes: one that returns a fn, or a bool read raw, would
// hand any program that imports the view a forged callable or a bool that
// is not 0 or 1, whatever the importer writes today.
//
// What: TestSysviewEmbedded_OpaqueGetterBits (no embedded opaque getter
// returns a fn, a ?fn, an array of them, a bool read without comparing its
// byte with 0, an array of bool, or a struct holding a bool) and
// TestSysviewEmbedded_ImporterFormat (each view's manifest records the
// importer format this mk writes, so the views follow the emitter).
//
// How: every item of every embedded archive is read; type aliases and
// struct fields are collected per view (a name another view qualifies is
// looked up in that view), and each getter's result type is resolved
// through them.

package cimport

import (
	"regexp"
	"strings"
	"testing"

	"mk/internal/sysview"
)

// sysviewTargets are the targets mk embeds views for.
var sysviewTargets = []string{"x86_64-windows", "x86_64-linux", "aarch64-linux"}

var (
	getterLine = regexp.MustCompile(`^export (\w+)\.(\w+)\(&self\): (.+) \{$`)
	aliasLine  = regexp.MustCompile(`^export type (\w+) = (.+)$`)
	structLine = regexp.MustCompile(`^export struct (\w+) \{$`)
	fieldLine  = regexp.MustCompile(`^\s+export \w+: (.+)$`)
	arrayHead  = regexp.MustCompile(`^\[[^\]]*\]`)
)

// viewTypes is what the getters' result types resolve through: aliases and
// struct field types, keyed by "view.Name".
type viewTypes struct {
	alias  map[string]string
	fields map[string][]string
}

// key is name as view sees it: "other.Name" is another view's.
func (vt *viewTypes) key(view, name string) (string, string) {
	if v, n, ok := strings.Cut(name, "."); ok {
		return v + "." + n, v
	}
	return view + "." + name, view
}

// resolve follows aliases from type name, seen from view, and reports the
// type with the view it was found in.
func (vt *viewTypes) resolve(view, typ string) (string, string) {
	for i := 0; i < 64; i++ {
		k, v := vt.key(view, typ)
		a, ok := vt.alias[k]
		if !ok {
			return typ, view
		}
		typ, view = a, v
	}
	return typ, view
}

// bad says what is wrong with a getter of result type typ in view whose
// body is body, or "".
func (vt *viewTypes) bad(view, typ, body string) string {
	t, v := vt.resolve(view, typ)
	arr := false
	for {
		h := arrayHead.FindString(t)
		if h == "" {
			break
		}
		arr = true
		t, v = vt.resolve(v, t[len(h):])
	}
	switch {
	case strings.HasPrefix(t, "fn(") || strings.HasPrefix(t, "?fn("):
		return "returns a fn"
	case t == "bool" && arr:
		return "returns an array of bool"
	case t == "bool" && !strings.Contains(body, ") != 0\n"):
		return "returns a bool read raw"
	case vt.holdsBool(v, t, 0):
		return "returns a struct holding a bool"
	}
	return ""
}

// holdsBool reports whether struct name of view has a bool field, directly,
// in an array or in a nested struct.
func (vt *viewTypes) holdsBool(view, name string, depth int) bool {
	k, v := vt.key(view, name)
	fs, ok := vt.fields[k]
	if !ok || depth > 16 {
		return false
	}
	for _, f := range fs {
		t, fv := vt.resolve(v, f)
		for {
			h := arrayHead.FindString(t)
			if h == "" {
				break
			}
			t, fv = vt.resolve(fv, t[len(h):])
		}
		if t == "bool" || vt.holdsBool(fv, t, depth+1) {
			return true
		}
	}
	return false
}

// sysviewItems is every item text of every view embedded for target, by
// view name.
func sysviewItems(t *testing.T, target string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, row := range sysview.ForTarget(target) {
		b, ok := sysview.Embedded(target, row.Name)
		if !ok {
			continue
		}
		a, err := sysview.Open(b)
		if err != nil {
			t.Fatalf("%s %s: %v", target, row.Name, err)
		}
		for i := 0; i < a.Len(); i++ {
			it, err := a.Item(i)
			if err != nil {
				t.Fatalf("%s %s item %d: %v", target, row.Name, i, err)
			}
			out[row.Name] = append(out[row.Name], it.Text)
		}
	}
	return out
}

func TestSysviewEmbedded_OpaqueGetterBits(t *testing.T) {
	for _, target := range sysviewTargets {
		t.Run(target, func(t *testing.T) {
			views := sysviewItems(t, target)
			if len(views) == 0 {
				t.Skipf("no views embedded for %s", target)
			}
			vt := &viewTypes{alias: map[string]string{}, fields: map[string][]string{}}
			for view, texts := range views {
				for _, text := range texts {
					lines := strings.Split(text, "\n")
					for i, l := range lines {
						if m := aliasLine.FindStringSubmatch(l); m != nil {
							vt.alias[view+"."+m[1]] = m[2]
						}
						if m := structLine.FindStringSubmatch(l); m != nil {
							k := view + "." + m[1]
							vt.fields[k] = []string{}
							for _, fl := range lines[i+1:] {
								if fl == "}" {
									break
								}
								if fm := fieldLine.FindStringSubmatch(fl); fm != nil {
									vt.fields[k] = append(vt.fields[k], fm[1])
								}
							}
						}
					}
				}
			}
			getters, bad := 0, 0
			for view, texts := range views {
				for _, text := range texts {
					lines := strings.Split(text, "\n")
					for i, l := range lines {
						m := getterLine.FindStringSubmatch(l)
						if m == nil || i+1 >= len(lines) || !strings.Contains(lines[i+1], `unsafe "the C member `) {
							continue
						}
						getters++
						end := i + 1
						for end < len(lines) && lines[end] != "}" {
							end++
						}
						body := strings.Join(lines[i:end], "\n") + "\n"
						if why := vt.bad(view, m[3], body); why != "" {
							bad++
							if bad <= 20 {
								t.Errorf("%s: %s.%s %s: %s", view, m[1], m[2], why, l)
							}
						}
					}
				}
			}
			if getters == 0 {
				t.Fatalf("no opaque getters found in the views of %s", target)
			}
			if bad > 20 {
				t.Errorf("%d getters in all", bad)
			}
		})
	}
}

func TestSysviewEmbedded_ImporterFormat(t *testing.T) {
	for _, target := range sysviewTargets {
		man := sysview.EmbeddedManifest(target)
		if man == "" {
			continue
		}
		for _, l := range strings.Split(man, "\n") {
			rest, ok := strings.CutPrefix(l, "  inputs    ")
			if !ok {
				continue
			}
			if !strings.Contains(" "+rest+" ", " importer="+ImporterFormat+" ") {
				t.Errorf("%s views.txt: inputs %q, want importer=%s", target, rest, ImporterFormat)
			}
		}
	}
}
