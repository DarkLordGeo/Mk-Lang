// Why: a C unit's inline assembly can read files of its own (.incbin,
// .include), which the integrated assembler opens through the -I path and
// no -MD list names, so an object key built from the dependency file does
// not cover them.
// What: asmFileText, which finds such a directive's spelling in a text,
// and cobjAsmFree and cobjDepsAsmFree, which clear a unit's source and
// command line and its dependencies for KindCObj.
// How: a scan of the text with backslash-newlines spliced, adjacent string
// literals joined and ASCII case folded, for ".incbin" or ".include"; a
// dependency that cannot be read counts as one that spells them.

package driver

import (
	"bytes"
	"os"

	"mk/internal/cimport"
)

// asmFileText reports whether text spells an assembler directive that reads
// a file: .incbin or .include, in any case (the assembler folds a
// directive's case), split across adjacent string literals ("." "incbin")
// or a backslash-newline. It reads the text as written, comments included,
// so a spelling it finds may be no directive (the object is then only
// uncached); a directive built by token pasting, by a macro of the
// assembler or from string escapes ("\x2eincbin") is not found.
func asmFileText(text string) bool {
	b := make([]byte, 0, len(text))
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case c == '\\' && i+1 < len(text) && text[i+1] == '\n':
			i++
			continue
		case c == '\\' && i+2 < len(text) && text[i+1] == '\r' && text[i+2] == '\n':
			i += 2
			continue
		case c == '"':
			// A literal's end and the next one's start, which C joins.
			j := i + 1
			for j < len(text) && (text[j] == ' ' || text[j] == '\t' || text[j] == '\n' || text[j] == '\r' || text[j] == '\f' || text[j] == '\v') {
				j++
			}
			if j < len(text) && text[j] == '"' {
				i = j
				continue
			}
		case 'A' <= c && c <= 'Z':
			c += 'a' - 'A'
		}
		b = append(b, c)
	}
	return bytes.Contains(b, []byte(".incbin")) || bytes.Contains(b, []byte(".include"))
}

// cobjAsmFree reports whether neither a unit's source src nor its command
// line args spells an assembler file directive (asmFileText): a unit that
// does is neither looked up nor stored in KindCObj.
func cobjAsmFree(src []byte, args []string) bool {
	if asmFileText(string(src)) {
		return false
	}
	for _, a := range args {
		if asmFileText(a) {
			return false
		}
	}
	return true
}

// cobjDepsAsmFree reports whether no dependency of a compile spells an
// assembler file directive (asmFileText); one that cannot be read may, so
// it is not free.
func cobjDepsAsmFree(deps []cimport.Dep) bool {
	for _, d := range deps {
		text, err := os.ReadFile(d.Path)
		if err != nil || asmFileText(string(text)) {
			return false
		}
	}
	return true
}
