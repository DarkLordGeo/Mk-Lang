// Why: executable and library bins share a front end but have distinct
// native placement steps.
// What: Session.Build drives the native build for each bin.
// How: check once, then build bins in order, with an optional workspace
// turn that protects destination checks and writes without delaying compilation.

package driver

import (
	"path/filepath"

	"mk/internal/diag"
)

// Build runs Check and, when the report is clean, stages 8 to 10 for every
// bin (or Config.Bin, or the file), writing executables to out (a file
// when the build has one bin, else a directory; "" means ./<bin>[.exe] in
// the working directory). Paths are returned in bin order. A usage error
// (an unknown --bin) is an E0001-free report
// with the error in err.
func (s *Session) Build(out string) (Result, []string, error) {
	return s.build(out, WorkspacePlacement{})
}

// Build runs the session's build, waiting for the member's placement turn
// before consulting or writing its destination.
func (p WorkspacePlacement) Build(s *Session, out string) (Result, []string, error) {
	return s.build(out, p)
}

func (s *Session) build(out string, placement WorkspacePlacement) (Result, []string, error) {
	s.forBuild = true
	s.startTools()
	defer s.joinTools()
	defer s.joinNativePrep()
	if r, paths, ok := s.tryFastBuild(out, placement); ok {
		return r, paths, nil
	}
	s.deferWalk = true // walktail.go; Check, Run and Test on this session walk synchronously
	defer func() { s.deferWalk = false }()
	r := s.runCheck()
	defer s.w.maybeGC() // once, after the executables are written
	p := s.p
	defer p.joinWalk() // never outlives the build
	// joined is the check's result once a deferred walk is through, and
	// whether the walk reported anything: then the report is a synchronous
	// walk's.
	joined := func() (Result, bool) {
		if p.tail == nil {
			return r, p.walkBad
		}
		bad := p.joinWalk()
		return p.result(s.w, s.cfg.MaxDiags), bad
	}
	if len(r.Report.Diags) > 0 {
		r, _ = joined()
		return s.verifiedReport(r), nil, nil
	}
	bins, err := s.bins()
	if err != nil {
		if wr, bad := joined(); bad {
			return wr, nil, nil
		}
		return r, nil, err
	}
	if d := notBuilt(s.cfg.Target); d != nil {
		if wr, bad := joined(); bad {
			return wr, nil, nil
		}
		s.p.diags = append(s.p.diags, d)
		return s.p.result(s.w, s.cfg.MaxDiags), nil, nil
	}
	defer s.startFastSnapshot(bins)()
	var paths []string
	var ds []*diag.Diagnostic
	fastOuts := make([]fastBinOut, len(bins))
	// Workspace fan-out uses the default destination. An explicit -o
	// may require consulting the destination before choosing a filename.
	if out != "" {
		placement.wait()
	}
	for bi, bin := range bins {
		dest := out
		if dest == "" || len(bins) > 1 || outIsDir(out) {
			dest = filepath.Join(out, bin.name+exeSuffix(s.cfg.Target))
		}
		// With the cache on, the link key also names a copy of the
		// executable under <cache>/bin, so a build whose key hits copies
		// it out and runs neither clang nor the link. MK_CACHE_VERIFY
		// links every time and compares the stored copy (native). A bin
		// with a linker script links every time: the key hashes the
		// script's bytes, not the files it names (INCLUDE, INPUT, GROUP,
		// SEARCH_DIR), which lld reads by path.
		if _, lib := libKind(bin.kind); lib {
			out, bds := s.buildLibrary(bin, out, len(bins) > 1, placement)
			ds = append(ds, bds...)
			if out != "" {
				paths = append(paths, out)
			}
			continue
		}
		keyed := ""
		if !s.cfg.NoCache && bin.script == "" {
			keyed = bin.name + exeSuffix(s.cfg.Target)
		}
		fastOuts[bi].name = bin.name
		exe, bds := s.nativeStored(bin, func(tmp string) (string, []*diag.Diagnostic) {
			if p.joinWalk() {
				return "", nil // no executable after an E0708 (walktail.go)
			}
			placement.wait()
			return placeExe(tmp, dest)
		}, keyed, &fastOuts[bi])
		ds = append(ds, bds...)
		if exe != "" {
			paths = append(paths, exe)
		}
	}
	if _, bad := joined(); bad {
		return p.result(s.w, s.cfg.MaxDiags), nil, nil // native's diagnostics are dropped (walktail.go)
	}
	if len(ds) > 0 {
		s.p.diags = append(s.p.diags, ds...)
		r = s.p.result(s.w, s.cfg.MaxDiags)
		return r, nil, nil
	}
	r = s.p.result(s.w, s.cfg.MaxDiags)
	r.Reached = StageNative
	s.recordFastBuild(bins, fastOuts, r)
	return r, paths, nil
}
