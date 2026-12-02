// Why: a link that fails on an undefined symbol an archive member
// references must say which archive and member ask for it, and why an
// archive usually asks for what std.libc lacks.
//
// What: archiveHint, the hint for such a symbol, and archiveReferrer, which
// reads lld's report for the archive and member that reference it, with
// the helper after.
//
// How: both read lld-link's and ld.lld's text as written; linkErrWith
// (links.go) puts them into each E0001.

package driver

import (
	"path/filepath"
	"strings"
)

// archiveHint is the hint for an undefined symbol of an archive
// member: the usual reasons an archive asks for what std.libc lacks.
// imported is a dllimport reference (lld-link's "__declspec(dllimport)
// X", ld.lld's "__imp_X").
func archiveHint(sym string, imported bool) string {
	if s, ok := strings.CutPrefix(sym, "__imp_"); ok {
		sym, imported = s, true
	}
	switch {
	case sym == "__security_cookie" || sym == "__security_check_cookie" || sym == "__GSHandlerCheck":
		return "the object was built with a stack protector: rebuild it with /GS- (clang: -fno-stack-protector)"
	case strings.HasPrefix(sym, "_RTC_"):
		return "the object was built with run-time checks: rebuild it without /RTC"
	case sym == "__acrt_iob_func":
		return "the archive needs a C runtime, which an Mk program does not link"
	case imported:
		return "the member imports it from a DLL (__declspec(dllimport)) that no link supplies: if it is the C runtime's, the archive needs a C runtime, which an Mk program does not link; otherwise name its DLL in links"
	case sym == "atexit" || sym == "_onexit" || sym == "__cxa_atexit":
		return "the member registers a function to run at exit, as a C++ static object with a destructor does, and an Mk program runs none: give such objects no destructors"
	case sym == "___chkstk_ms" || sym == "__main":
		return "this is a MinGW object, which mk does not link: rebuild it with clang or MSVC for the target"
	}
	return ""
}

// archiveReferrer finds, in lld's report of the undefined symbol sym, the
// archive and member that reference it: lld-link writes
// ">>> referenced by <archive>(<member>):(<function>)" and ld.lld
// ">>>               <member>:(<function>) in archive <archive>". "" when
// no archive member references it.
func archiveReferrer(stderr, sym string) (archive, member string) {
	i := strings.Index(stderr, "undefined symbol: "+sym)
	if i < 0 {
		return "", ""
	}
	rest := stderr[i:]
	lines := strings.Split(strings.ReplaceAll(rest, "\r", ""), "\n")
	for _, line := range lines[1:] {
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(t, ">>>") {
			break
		}
		t = strings.TrimSpace(strings.TrimPrefix(t, ">>>"))
		t = strings.TrimPrefix(t, "referenced by ")
		if a := after(t, " in archive "); a != "" {
			m, _, _ := strings.Cut(t, ":(")
			return strings.TrimSpace(a), filepath.Base(strings.TrimSpace(m))
		}
		// lld-link: <archive>(<member>):(<function>)
		if j := strings.Index(t, ".lib("); j >= 0 {
			k := strings.Index(t[j:], ")")
			if k > 0 {
				return t[:j+4], t[j+5 : j+k]
			}
		}
		if j := strings.Index(t, ".a("); j >= 0 {
			k := strings.Index(t[j:], ")")
			if k > 0 {
				return t[:j+2], t[j+3 : j+k]
			}
		}
	}
	return "", ""
}

// after is the text of s after sep, or "" when s holds no sep.
func after(s, sep string) string {
	if i := strings.Index(s, sep); i >= 0 {
		return s[i+len(sep):]
	}
	return ""
}
