// Why: a macOS link names a library by a text stub (.tbd) or the dylib
// itself, and the driver must know, before ld64.lld runs, the install name
// the executable will load, whether the library is built for the target,
// and which names it exports: those decide the manifest's faults, which
// libraries go on the link line and which extern vars would bind to one.
//
// What: machoExports, readMachoLib (one library for one target), the TAPI
// readers for the YAML stubs of versions 1 to 4 (tapiYAML) and the JSON
// stubs of version 5 (tapiJSON), and dylibExports for a Mach-O dylib, thin
// or universal.
//
// How: a YAML stub is read as the subset Apple's tools write: documents
// between "---" and "...", top-level "key: value" lines, flow lists that may
// span lines, and block sequences of such maps (exports, reexports,
// reexported-libraries). The first document is the library; a later one is
// a library it re-exports, whose names it supplies too. Names are kept as C
// spells them, without Mach-O's leading '_'; Objective-C classes, which no
// Mk extern can name, are left out.

package driver

import (
	"bytes"
	"debug/macho"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// machoExports is what a link reads of one macOS library for one target:
// its install name, the names it exports as functions, and those it
// exports as data. A version 1 to 4 stub does not tell functions from
// data, so all its names are funcs.
type machoExports struct {
	install string
	funcs   map[string]bool
	data    map[string]bool
}

// tapiTarget is TAPI's name of a macOS target's platform: "arm64-macos" or
// "x86_64-macos".
func tapiTarget(arch string) string { return arch + "-macos" }

// readMachoLib reads the stub or dylib raw (ext ".tbd" or ".dylib") for
// the ld64 architecture arch ("arm64", "x86_64").
func readMachoLib(raw []byte, ext, arch string) (*machoExports, error) {
	if ext == ".dylib" {
		return dylibExports(raw, arch)
	}
	if t := bytes.TrimSpace(raw); len(t) > 0 && t[0] == '{' {
		return tapiJSON(raw, tapiTarget(arch))
	}
	return tapiYAML(string(raw), arch)
}

// cName is a Mach-O symbol as C spells it: without the leading '_'. A name
// without one is no C name and gives "".
func cName(sym string) string {
	if n, ok := strings.CutPrefix(sym, "_"); ok {
		return n
	}
	return ""
}

// tapiDoc is one YAML document of a stub: its top-level scalars and lists,
// and its block sequences of maps.
type tapiDoc struct {
	tag    string // the "---" line's tag, "!tapi-tbd-v3" or ""
	scalar map[string]string
	list   map[string][]string
	seq    map[string][]tapiItem
}

// tapiItem is one map of a block sequence: flow lists and scalars by key.
type tapiItem struct {
	list   map[string][]string
	scalar map[string]string
}

// tapiYAML reads a YAML stub of TAPI version 1 to 4 for arch.
func tapiYAML(text, arch string) (*machoExports, error) {
	docs, err := tapiDocs(text)
	if err != nil {
		return nil, err
	}
	if len(docs) == 0 {
		return nil, errors.New("no TAPI document (a stub begins with \"--- !tapi-tbd\")")
	}
	target := tapiTarget(arch)
	// A stub of version 1 to 3 names architectures and one platform.
	if p := docs[0].scalar["platform"]; p != "" && p != "macosx" && p != "macos" {
		return nil, fmt.Errorf("the stub is for platform %s, not macOS", p)
	}
	// matches reports whether an item or document covers arch: version 4
	// names targets ("arm64-macos"), versions 1 to 3 architectures.
	matches := func(list map[string][]string) bool {
		if ts, ok := list["targets"]; ok {
			return slices.Contains(ts, target)
		}
		return slices.Contains(list["archs"], arch)
	}
	byName := map[string]*tapiDoc{}
	for i := range docs {
		if n := docs[i].scalar["install-name"]; n != "" {
			if _, dup := byName[n]; !dup {
				byName[n] = &docs[i]
			}
		}
	}
	main := &docs[0]
	out := &machoExports{install: main.scalar["install-name"], funcs: map[string]bool{}, data: map[string]bool{}}
	if out.install == "" {
		return nil, errors.New("the stub names no install-name")
	}
	if !matches(main.list) {
		have := main.list["targets"]
		if have == nil {
			have = main.list["archs"]
		}
		return nil, fmt.Errorf("the stub is built for %s, not %s", strings.Join(have, ", "), target)
	}
	seen := map[*tapiDoc]bool{}
	missing := ""
	reexport := func(lib string, visit func(*tapiDoc)) {
		if r := byName[lib]; r != nil {
			visit(r)
		} else if missing == "" {
			missing = lib
		}
	}
	var visit func(d *tapiDoc)
	visit = func(d *tapiDoc) {
		if seen[d] {
			return
		}
		seen[d] = true
		for _, key := range []string{"exports", "reexports"} {
			for _, it := range d.seq[key] {
				if !matches(it.list) {
					continue
				}
				for _, k := range []string{"symbols", "weak-symbols", "weak-def-symbols"} {
					for _, s := range it.list[k] {
						if n := cName(s); n != "" {
							out.funcs[n] = true
						}
					}
				}
				for _, s := range it.list["thread-local-symbols"] {
					if n := cName(s); n != "" {
						out.data[n] = true
					}
				}
				// Version 1 to 3 list the re-exported libraries in an export
				// entry, version 4 in reexported-libraries.
				for _, lib := range it.list["re-exports"] {
					reexport(lib, visit)
				}
			}
		}
		for _, it := range d.seq["reexported-libraries"] {
			if !matches(it.list) {
				continue
			}
			for _, lib := range it.list["libraries"] {
				reexport(lib, visit)
			}
		}
	}
	visit(main)
	if missing != "" {
		return nil, reexportFault(missing)
	}
	return out, nil
}

// tapiDocs splits a YAML stub into its documents and reads each.
func tapiDocs(text string) ([]tapiDoc, error) {
	var docs []tapiDoc
	var cur *tapiDoc
	var body []string
	var start int
	flush := func() error {
		if cur == nil {
			return nil
		}
		if err := cur.read(body, start); err != nil {
			return err
		}
		docs = append(docs, *cur)
		cur, body = nil, nil
		return nil
	}
	for i, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "---"):
			if err := flush(); err != nil {
				return nil, err
			}
			cur = &tapiDoc{tag: strings.TrimSpace(line[3:]), scalar: map[string]string{}, list: map[string][]string{}, seq: map[string][]tapiItem{}}
			start = i + 2
		case strings.TrimSpace(line) == "...":
			if err := flush(); err != nil {
				return nil, err
			}
		case cur != nil:
			body = append(body, line)
		case strings.TrimSpace(line) != "" && !strings.HasPrefix(strings.TrimSpace(line), "#"):
			return nil, fmt.Errorf("line %d: text outside a TAPI document", i+1)
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return docs, nil
}

// read fills the document from its lines; first is the first line's
// number, for errors.
func (d *tapiDoc) read(lines []string, first int) error {
	// Join the lines of a flow list that spans several.
	type logical struct {
		n      int
		indent int
		text   string
	}
	var ls []logical
	depth := 0
	for i, raw := range lines {
		t := strings.TrimSpace(raw)
		if depth > 0 {
			ls[len(ls)-1].text += " " + t
		} else {
			if t == "" || strings.HasPrefix(t, "#") {
				continue
			}
			ls = append(ls, logical{n: first + i, indent: len(raw) - len(strings.TrimLeft(raw, " ")), text: t})
		}
		depth += bracketDepth(t)
		if depth < 0 {
			return fmt.Errorf("line %d: ']' closes no list", first+i)
		}
	}
	if depth != 0 {
		return fmt.Errorf("line %d: a list is not closed", ls[len(ls)-1].n)
	}
	var seqKey string // the top-level key whose block sequence is open
	var item *tapiItem
	itemIndent := -1
	for _, l := range ls {
		text := l.text
		indent := l.indent
		isItem := strings.HasPrefix(text, "- ") || text == "-"
		if isItem {
			text = strings.TrimSpace(strings.TrimPrefix(text, "-"))
			indent += 2
		}
		key, val, ok := tapiKey(text)
		switch {
		case l.indent == 0 && !isItem:
			if !ok {
				return fmt.Errorf("line %d: %q is not key: value", l.n, text)
			}
			seqKey, item = "", nil
			switch {
			case val == "":
				seqKey = key
				d.seq[key] = nil
			case strings.HasPrefix(val, "["):
				d.list[key] = flowList(val)
			default:
				d.scalar[key] = unquote(val)
			}
		case seqKey == "":
			return fmt.Errorf("line %d: indented text outside a list", l.n)
		case isItem:
			d.seq[seqKey] = append(d.seq[seqKey], tapiItem{list: map[string][]string{}, scalar: map[string]string{}})
			item = &d.seq[seqKey][len(d.seq[seqKey])-1]
			itemIndent = indent
			if ok {
				item.set(key, val)
			}
		case item != nil && indent == itemIndent && ok:
			item.set(key, val)
		case item != nil && indent > itemIndent:
			// A nested value of an item's key: no field mk reads.
		default:
			return fmt.Errorf("line %d: %q is not part of a list item", l.n, text)
		}
	}
	return nil
}

// set records one key of an item.
func (it *tapiItem) set(key, val string) {
	if strings.HasPrefix(val, "[") {
		it.list[key] = flowList(val)
	} else {
		it.scalar[key] = unquote(val)
	}
}

// bracketDepth is the change in flow-list depth over t, outside quotes.
func bracketDepth(t string) int {
	d := 0
	var q byte
	for i := 0; i < len(t); i++ {
		c := t[i]
		switch {
		case q != 0:
			if c == q {
				q = 0
			}
		case c == '\'' || c == '"':
			q = c
		case c == '[':
			d++
		case c == ']':
			d--
		}
	}
	return d
}

// tapiKey splits "key: value" at the first ':' that ends the line or is
// followed by a space, outside quotes; ok is false for a line with no key.
func tapiKey(t string) (key, val string, ok bool) {
	var q byte
	for i := 0; i < len(t); i++ {
		c := t[i]
		switch {
		case q != 0:
			if c == q {
				q = 0
			}
		case c == '\'' || c == '"':
			q = c
		case c == '[' || c == '{':
			return "", "", false
		case c == ':' && (i+1 == len(t) || t[i+1] == ' '):
			return strings.TrimSpace(t[:i]), strings.TrimSpace(t[i+1:]), true
		}
	}
	return "", "", false
}

// flowList reads a flow list "[ a, 'b', "c" ]".
func flowList(v string) []string {
	v = strings.TrimSpace(v)
	v = strings.TrimSuffix(strings.TrimPrefix(v, "["), "]")
	var out []string
	var q byte
	startAt := 0
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, unquote(s))
		}
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case q != 0:
			if c == q {
				q = 0
			}
		case c == '\'' || c == '"':
			q = c
		case c == ',':
			add(v[startAt:i])
			startAt = i + 1
		}
	}
	add(v[startAt:])
	return out
}

// unquote strips YAML's single or double quotes from a scalar (” is a
// quote inside single quotes, \" and \\ inside double quotes).
func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(s[1 : len(s)-1])
	}
	return s
}

// tapiV5 is a version 5 stub: the library and the libraries it inlines.
type tapiV5 struct {
	Version   int        `json:"tapi_tbd_version"`
	Main      *tapiV5Lib `json:"main_library"`
	Libraries []tapiV5Lib
}

// tapiV5Target is one target a version 5 library is built for.
type tapiV5Target struct {
	Target string `json:"target"`
}

type tapiV5Lib struct {
	TargetInfo   []tapiV5Target `json:"target_info"`
	InstallNames []struct {
		Name    string   `json:"name"`
		Targets []string `json:"targets"`
	} `json:"install_names"`
	Exported   []tapiV5Syms `json:"exported_symbols"`
	Reexported []tapiV5Syms `json:"reexported_symbols"`
	ReexLibs   []struct {
		Names   []string `json:"names"`
		Targets []string `json:"targets"`
	} `json:"reexported_libraries"`
}

type tapiV5Syms struct {
	Targets []string     `json:"targets"`
	Data    tapiV5Groups `json:"data"`
	Text    tapiV5Groups `json:"text"`
}

type tapiV5Groups struct {
	Global      []string `json:"global"`
	Weak        []string `json:"weak"`
	ThreadLocal []string `json:"thread_local"`
}

// install is the library's install name for target, "" when none.
func (l *tapiV5Lib) install(target string) string {
	for _, n := range l.InstallNames {
		if len(n.Targets) == 0 || slices.Contains(n.Targets, target) {
			return n.Name
		}
	}
	return ""
}

// tapiJSON reads a version 5 stub for target ("arm64-macos").
func tapiJSON(raw []byte, target string) (*machoExports, error) {
	var f tapiV5
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, err
	}
	if f.Version != 5 || f.Main == nil {
		return nil, fmt.Errorf("a JSON stub of TAPI version %d with no main_library is not one mk reads (version 5)", f.Version)
	}
	var targets []string
	for _, ti := range f.Main.TargetInfo {
		targets = append(targets, ti.Target)
	}
	if !slices.Contains(targets, target) {
		return nil, fmt.Errorf("the stub is built for %s, not %s", strings.Join(targets, ", "), target)
	}
	out := &machoExports{install: f.Main.install(target), funcs: map[string]bool{}, data: map[string]bool{}}
	if out.install == "" {
		return nil, errors.New("the stub names no install name")
	}
	seen := map[*tapiV5Lib]bool{}
	missing := ""
	var visit func(l *tapiV5Lib)
	visit = func(l *tapiV5Lib) {
		if seen[l] {
			return
		}
		seen[l] = true
		if len(l.TargetInfo) > 0 && !slices.ContainsFunc(l.TargetInfo, func(ti tapiV5Target) bool { return ti.Target == target }) {
			return // an inlined library not built for target
		}
		for _, group := range [][]tapiV5Syms{l.Exported, l.Reexported} {
			for _, s := range group {
				if len(s.Targets) > 0 && !slices.Contains(s.Targets, target) {
					continue
				}
				for _, names := range [][]string{s.Text.Global, s.Text.Weak} {
					for _, n := range names {
						if c := cName(n); c != "" {
							out.funcs[c] = true
						}
					}
				}
				for _, names := range [][]string{s.Data.Global, s.Data.Weak, s.Data.ThreadLocal, s.Text.ThreadLocal} {
					for _, n := range names {
						if c := cName(n); c != "" {
							out.data[c] = true
						}
					}
				}
			}
		}
		for _, rl := range l.ReexLibs {
			if len(rl.Targets) > 0 && !slices.Contains(rl.Targets, target) {
				continue
			}
			for _, name := range rl.Names {
				found := false
				for i := range f.Libraries {
					if f.Libraries[i].install(target) == name {
						found = true
						visit(&f.Libraries[i])
					}
				}
				if !found && missing == "" {
					missing = name
				}
			}
		}
	}
	visit(f.Main)
	if missing != "" {
		return nil, reexportFault(missing)
	}
	return out, nil
}

// reexportFault is the error of a library that re-exports one its file
// does not hold: ld64.lld reads every re-exported library, and mk reads no
// SDK to find it in.
func reexportFault(install string) error {
	return fmt.Errorf("it re-exports %s, which ld64.lld must read and the file does not hold: inline that library's document in the stub, or link it apart", install)
}

// machoCPU is debug/macho's CPU of an ld64 architecture.
func machoCPU(arch string) macho.Cpu {
	if arch == "arm64" {
		return macho.CpuArm64
	}
	return macho.CpuAmd64
}

// machoCPUName is ld64's name of a CPU, debug/macho's for one mk does not
// target.
func machoCPUName(c macho.Cpu) string {
	switch c {
	case macho.CpuArm64:
		return "arm64"
	case macho.CpuAmd64:
		return "x86_64"
	}
	return c.String()
}

// lcIDDylib is the load command that holds a dylib's own install name,
// lcReexportDylib one that names a library the dylib re-exports.
const (
	lcIDDylib       = 0xd
	lcReexportDylib = 0x8000001f
)

// loadName is the name a dylib load command b holds at offset off.
func loadName(b []byte, off uint32) string {
	if off < 24 || int(off) >= len(b) {
		return ""
	}
	name := b[off:]
	if i := bytes.IndexByte(name, 0); i >= 0 {
		name = name[:i]
	}
	return string(name)
}

// dylibExports reads a Mach-O dylib, thin or universal (the slice
// ld64.lld reads for arch, machoSliceFor), for arch: its install name (LC_ID_DYLIB) and its defined external symbols, a function
// when its section is in __TEXT, else data.
func dylibExports(raw []byte, arch string) (*machoExports, error) {
	var f *macho.File
	if ff, err := macho.NewFatFile(bytes.NewReader(raw)); err == nil {
		var have []string
		for _, a := range ff.Arches {
			if f == nil && machoSliceFor(a.Cpu, a.SubCpu, arch) {
				f = a.File
			}
			have = append(have, machoArchName(a.Cpu, a.SubCpu))
		}
		if f == nil {
			return nil, fmt.Errorf("the universal dylib holds %s, not %s", strings.Join(have, ", "), arch)
		}
	} else {
		thin, err := macho.NewFile(bytes.NewReader(raw))
		if err != nil {
			return nil, errors.New("not a Mach-O file")
		}
		f = thin
	}
	if f.Type != macho.TypeDylib {
		return nil, fmt.Errorf("a Mach-O file of type %d, not a dylib", f.Type)
	}
	if f.Cpu != machoCPU(arch) {
		return nil, fmt.Errorf("the dylib is built for %s, not %s", machoCPUName(f.Cpu), arch)
	}
	out := &machoExports{funcs: map[string]bool{}, data: map[string]bool{}}
	for _, l := range f.Loads {
		b := l.Raw()
		if len(b) >= 24 && f.ByteOrder.Uint32(b) == lcReexportDylib {
			return nil, reexportFault(loadName(b, f.ByteOrder.Uint32(b[8:])))
		}
		if len(b) < 24 || f.ByteOrder.Uint32(b) != lcIDDylib {
			continue
		}
		out.install = loadName(b, f.ByteOrder.Uint32(b[8:]))
	}
	if out.install == "" {
		return nil, errors.New("the dylib has no install name (LC_ID_DYLIB)")
	}
	if f.Symtab != nil {
		for _, s := range f.Symtab.Syms {
			const nExt, nType, nSect, nStab = 0x01, 0x0e, 0x0e, 0xe0
			if s.Type&nStab != 0 || s.Type&nExt == 0 || s.Type&nType != nSect {
				continue
			}
			n := cName(s.Name)
			if n == "" {
				continue
			}
			if s.Sect >= 1 && int(s.Sect) <= len(f.Sections) && f.Sections[s.Sect-1].Seg == "__TEXT" {
				out.funcs[n] = true
			} else {
				out.data[n] = true
			}
		}
	}
	return out, nil
}
