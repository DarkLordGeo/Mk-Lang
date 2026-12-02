// Why: the hand-written guides of doc/std/core.md and doc/std/coll.md are
// where a reader looks for a task, so the capacity calls of the core
// collections and the map Clear must be listed there, and no guide sentence
// may still say that a map's table never shrinks.
// What: TestCollCapacityGuideMapShrink, TestCollCapacityGuideTaskTables,
// TestCollCapacityGuideClearChecks and TestCollCapacityGuideDeque.
// How: text scans of the guide part of each page (before its generated API
// section), by section and by task-table row; the package imports only the
// Go standard library.

package std

import (
	"regexp"
	"strings"
	"testing"
)

// collGuide returns the hand-written part of a doc/std page: everything
// before its generated API section.
func collGuide(t *testing.T, rel string) string {
	t.Helper()
	text := readText(t, rel)
	guide, _, ok := strings.Cut(text, "<!-- api:begin -->")
	if !ok {
		t.Fatalf("%s: no <!-- api:begin --> marker", rel)
	}
	return guide
}

// collSection returns the text of a guide from the line "## head" up to the
// next "## " heading.
func collSection(t *testing.T, guide, where, head string) string {
	t.Helper()
	_, rest, ok := strings.Cut(guide, "\n## "+head+"\n")
	if !ok {
		t.Fatalf("%s: no section %q", where, head)
	}
	body, _, _ := strings.Cut(rest, "\n## ")
	return body
}

// collMissing returns the names that do not occur as whole words in s.
func collMissing(s string, names ...string) []string {
	var out []string
	for _, n := range names {
		if !regexp.MustCompile(`\b` + regexp.QuoteMeta(n) + `\b`).MatchString(s) {
			out = append(out, n)
		}
	}
	return out
}

// collTableRow returns the first table row of section that passes keep,
// or "" when none does.
func collTableRow(section string, keep func(row string) bool) string {
	for _, l := range strings.Split(section, "\n") {
		if strings.HasPrefix(l, "|") && keep(l) {
			return l
		}
	}
	return ""
}

func TestCollCapacityGuideMapShrink(t *testing.T) {
	t.Parallel()
	for _, rel := range []string{"../doc/std/core.md", "../doc/std/coll.md"} {
		guide := collGuide(t, rel)
		if m := regexp.MustCompile(`(?i)[^.\n]*\b(never|does not|cannot) shrinks?\b[^.\n]*`).FindString(guide); m != "" {
			t.Errorf("%s: the guide still says %q, but ShrinkToFit shrinks", rel, strings.TrimSpace(m))
		}
	}
	maps := collSection(t, collGuide(t, "../doc/std/core.md"), "core.md", "Maps and sets")
	var iter string
	for _, l := range strings.Split(maps, "\n") {
		if strings.HasPrefix(l, "- `Iter` and `IterMut`") {
			iter = l
		}
	}
	if iter == "" {
		t.Fatal("core.md: Maps and sets has no `Iter` and `IterMut` cost line")
	}
	if !strings.Contains(iter, "only `ShrinkToFit` makes the table smaller") {
		t.Errorf("core.md: the map iteration cost line does not say that only ShrinkToFit makes the table smaller:\n%s", iter)
	}
}

func TestCollCapacityGuideTaskTables(t *testing.T) {
	t.Parallel()
	guide := collGuide(t, "../doc/std/core.md")
	for _, c := range []struct {
		head  string
		names []string
	}{
		{"Slices and lists", []string{"WithCapacity", "Reserve", "Cap", "ShrinkToFit"}},
		{"Maps and sets", []string{"WithCapacity", "Reserve", "Cap", "ShrinkToFit", "Clear"}},
	} {
		section := collSection(t, guide, "core.md", c.head)
		row := collTableRow(section, func(r string) bool { return len(collMissing(r, c.names...)) == 0 })
		if row == "" {
			best := collTableRow(section, func(r string) bool { return strings.Contains(r, "WithCapacity") })
			t.Errorf("core.md: no row of the %s task table names %v (closest row misses %v)", c.head, c.names, collMissing(best, c.names...))
		}
	}
	// The map table's Delete row covers emptying the map as well.
	maps := collSection(t, guide, "core.md", "Maps and sets")
	del := collTableRow(maps, func(r string) bool { return strings.HasPrefix(r, "| Delete") })
	if m := collMissing(del, "Remove", "Clear"); len(m) != 0 {
		t.Errorf("core.md: the map table's Delete row misses %v: %q", m, del)
	}
}

func TestCollCapacityGuideClearChecks(t *testing.T) {
	t.Parallel()
	rel := collSection(t, collGuide(t, "../doc/std/core.md"), "core.md", "Releasing what a container holds")
	var clear string
	for _, l := range strings.Split(rel, "\n") {
		if strings.HasPrefix(l, "- `Clear` of ") {
			clear = l
		}
	}
	if clear == "" {
		t.Fatal("core.md: the run-time checks list has no `Clear` line")
	}
	if m := collMissing(clear, "HeapList", "HeapMap", "TextMap"); len(m) != 0 {
		t.Errorf("core.md: the run-time check of Clear on linear values misses %v: %q", m, clear)
	}
}

func TestCollCapacityGuideDeque(t *testing.T) {
	t.Parallel()
	guide := collGuide(t, "../doc/std/coll.md")
	pieces := collSection(t, guide, "coll.md", "The main pieces")
	names := []string{"WithCapacity", "Reserve", "Cap", "ShrinkToFit"}
	row := collTableRow(pieces, func(r string) bool { return strings.Contains(r, "`Deque`:") })
	if row == "" {
		t.Fatal("coll.md: The main pieces has no Deque row")
	}
	if m := collMissing(row, names...); len(m) != 0 {
		t.Errorf("coll.md: the Deque row of The main pieces misses %v: %q", m, row)
	}
	cost := collSection(t, guide, "coll.md", "Memory and cost")
	if m := collMissing(cost, names...); len(m) != 0 {
		t.Errorf("coll.md: Memory and cost does not say what %v cost on a Deque", m)
	}
}
