// Why: compiler tests need small sources, manifests and stand-in preludes.
// What: CheckText, Manifest, FakePreludeText and a temporary tree writer.
// How: check through the driver and render fixtures in compiler field order.

// Package drivertest provides shared compiler test helpers. Driver's own
// tests keep private versions because driver cannot import this package.
package drivertest

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mk/internal/driver"
)

// CheckText checks one file holding src and returns the session's result.
func CheckText(t *testing.T, src string) driver.Result {
	t.Helper()
	file := filepath.Join(t.TempDir(), "main.mk")
	if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := driver.NewSession(driver.Config{Root: file, LazyStd: true})
	if err != nil {
		t.Fatal(err)
	}
	return s.Check()
}

// Manifest returns a pkg.mk literal with defaults for the base fields not
// set in over. Values in over are Mk expressions.
func Manifest(over map[string]string) string {
	vals := map[string]string{"name": `"p"`, "bins": "[]", "deps": "[]", "c_sources": "[]", "c_imports": "[]",
		"asm_sources": "[]", "targets": "[]", "unsafe_modules": "[]", "links": "[]"}
	maps.Copy(vals, over)
	var b strings.Builder
	b.WriteString("const Package = pkg.Package(\n")
	for _, f := range driver.ManifestFields() {
		fmt.Fprintf(&b, "    %s: %s,\n", f, vals[f])
	}
	b.WriteString(")\n")
	return b.String()
}

// FakePreludeText declares stand-ins for the prelude names (Path as a struct).
func FakePreludeText() string {
	var b strings.Builder
	generic := map[string]string{"Box": "[T]", "Cell": "[T]", "Chan": "[T]", "Guard": "[T]", "HeapList": "[T]",
		"HeapMap": "[K, V]", "List": "[T]", "Map": "[K, V]", "MapIter": "[K, V]", "Mutex": "[T]", "Set": "[T]",
		"Scope": "[E]", "TextMap": "[V]", "TextMapIter": "[V]"}
	for _, n := range driver.PreludeNames() {
		switch n {
		case "Canceled", "Closed", "OutOfMemory", "ParseError", "ReadError", "Utf8Error", "WriteError":
			fmt.Fprintf(&b, "export error %s\n", n)
		case "Eq", "Ord", "Hash", "Format", "Writer", "Reader":
			fmt.Fprintf(&b, "export interface %s {}\n", n)
		case "Slice":
			b.WriteString("export interface Slice[T] {}\n")
		case "Print":
			b.WriteString("export Print(x: int)\n")
		case "Arch", "Os", "StackSize":
			fmt.Fprintf(&b, "export enum %s { A }\n", n)
		default:
			fmt.Fprintf(&b, "export struct %s%s {}\n", n, generic[n])
		}
	}
	return b.String()
}

// writeTree writes files (slash paths to text) under a temporary directory
// and returns the directory.
func writeTree(t testing.TB, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for _, path := range slices.Sorted(maps.Keys(files)) {
		full := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(files[path]), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}
