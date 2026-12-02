// Why: the compiler and test runner must agree on test module selection and
// on which targets can build an executable.
//
// What: Session.selectsStdTest, Session.testModules, ProfileTest and NotBuilt.
//
// How: selection reads the session's existing module lists, and target
// refusal uses the same diagnostic as builds and runs.

package driver

import (
	"mk/internal/diag"
	"mk/internal/types"
)

// ProfileTest is types.TestProfile, for cmd/mk: mk test's profile
// (contracts on, the counting heap).
const ProfileTest = types.TestProfile

// selectsStdTest reports whether mod matches Config.StdTests under this
// session's exact/prefix mode.
func (s *Session) selectsStdTest(mod string) bool {
	if s.exactStd {
		return mod == s.cfg.StdTests
	}
	return stdSelects(s.cfg.StdTests, mod)
}

// testModules are the modules whose test blocks mk test runs: the
// package's, or with Config.StdTests the std modules it selects (the
// module itself and the modules under it, or exact with TestOptions.ExactStd).
func (s *Session) testModules() []*modNode {
	if s.cfg.StdTests == "" {
		return s.pkgB.mods
	}
	var out []*modNode
	for _, m := range s.stdB.mods {
		if m.std && s.selectsStdTest(m.path) {
			out = append(out, m)
		}
	}
	return out
}

// NotBuilt returns nil for a buildable target or an E0202 diagnostic for a
// checked-only target.
func NotBuilt(t types.Target) *diag.Diagnostic { return notBuilt(t) }
