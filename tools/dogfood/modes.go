// Why: a dogfood case must print the same on every backend and profile it
// is built in, so the harness builds and runs each case in several modes:
// the LLVM backend in dev and release, and the native backend in dev.
//
// What: Mode and allModes (llvm-dev, native-dev, llvm-release), parseModes
// for -modes and -profile, modesFor (the modes a target runs in), and
// RunReport.mode and buildFlags.
//
// How: a mode is a profile (the case files it reads, qualified by dev or
// release) and a backend; native-dev reads the dev files and builds with
// --backend=native, which emits x86-64 COFF and ELF objects only, so it runs
// on the hosted targets alone. The modes always run in allModes' order, so
// the first one a case ran in is the one the others are compared with.

package main

import (
	"fmt"
	"strings"
)

// Mode is one way a dogfood is built: a profile and a backend.
type Mode struct {
	Name    string
	Profile string // "dev" or "release": the case files it reads
	Native  bool   // mk build --backend=native
}

// allModes are the modes, in the order runs are made and compared.
var allModes = []Mode{
	{Name: "llvm-dev", Profile: "dev"},
	{Name: "native-dev", Profile: "dev", Native: true},
	{Name: "llvm-release", Profile: "release"},
}

// nativeTargets are the targets the native backend emits objects for.
var nativeTargets = []string{targetWindows, targetLinux}

func modeNamed(name string) (Mode, bool) {
	for _, m := range allModes {
		if m.Name == name {
			return m, true
		}
	}
	return Mode{}, false
}

func modeNames(ms []Mode) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Name)
	}
	return out
}

// parseModes reads -modes and -profile (set says which was given): -modes
// names modes, -profile the LLVM modes by their profile, and neither is
// every mode. Giving both is an error. The modes come back in allModes'
// order, each once.
func parseModes(modes, profile string, modesSet, profileSet bool) ([]Mode, error) {
	want := map[string]bool{}
	switch {
	case modesSet && profileSet:
		return nil, fmt.Errorf("give -modes or -profile, not both (-profile dev,release is -modes llvm-dev,llvm-release)")
	case profileSet:
		ps := splitList(profile)
		if len(ps) == 0 {
			return nil, fmt.Errorf("-profile %q names no profile: want dev, release or both", profile)
		}
		for _, p := range ps {
			if !contains(profiles, p) {
				return nil, fmt.Errorf("-profile %q: want dev, release or both", p)
			}
			want["llvm-"+p] = true
		}
	case modesSet:
		ns := splitList(modes)
		if len(ns) == 0 {
			return nil, fmt.Errorf("-modes %q names no mode: want some of %s", modes, strings.Join(modeNames(allModes), ","))
		}
		for _, n := range ns {
			if _, ok := modeNamed(n); !ok {
				return nil, fmt.Errorf("-modes %q: want some of %s", n, strings.Join(modeNames(allModes), ","))
			}
			want[n] = true
		}
	default:
		for _, m := range allModes {
			want[m.Name] = true
		}
	}
	var out []Mode
	for _, m := range allModes {
		if want[m.Name] {
			out = append(out, m)
		}
	}
	return out, nil
}

// modesFor are the harness's modes that run on target: the native modes
// only on the targets the native backend emits objects for.
func (h *harness) modesFor(target string) []Mode {
	var out []Mode
	for _, m := range h.modes {
		if m.Native && !contains(nativeTargets, target) {
			continue
		}
		out = append(out, m)
	}
	return out
}

// checkModes is an error when no mode runs on any of the targets, and
// notes each requested mode a target does not run in.
func (h *harness) checkModes() ([]string, error) {
	var notes []string
	ran := false
	for _, t := range h.targets {
		got := h.modesFor(t)
		if len(got) > 0 {
			ran = true
		}
		for _, m := range h.modes {
			if !contains(modeNames(got), m.Name) {
				notes = append(notes, fmt.Sprintf("%s does not run on %s: the native backend emits objects for %s only", m.Name, t, strings.Join(nativeTargets, " and ")))
			}
		}
	}
	if !ran {
		return nil, fmt.Errorf("-modes %s: no mode runs on %s (the native backend emits objects for %s only)", strings.Join(modeNames(h.modes), ","), strings.Join(h.targets, ","), strings.Join(nativeTargets, " and "))
	}
	return notes, nil
}

// mode is the run's mode: the one named by Mode, or the LLVM mode of its
// profile.
func (rr *RunReport) mode() Mode {
	if m, ok := modeNamed(rr.Mode); ok {
		return m
	}
	return Mode{Name: "llvm-" + rr.Profile, Profile: rr.Profile}
}

// buildFlags are the mk build and mk test flags of the run's mode.
func (rr *RunReport) buildFlags() []string {
	var out []string
	m := rr.mode()
	if m.Profile == "release" {
		out = append(out, "--release")
	}
	if m.Native {
		out = append(out, "--backend=native")
	}
	return out
}
