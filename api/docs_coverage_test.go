package api

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// emittedErrorCodes reads the codes the handlers answer with. A code lives in
// the first lowercase string literal after a WriteError call, which may wrap
// across lines; WriteFieldErrors always answers validation_failed.
func emittedErrorCodes(t *testing.T) map[string]bool {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("list api sources: %v", err)
	}
	callPattern := regexp.MustCompile(`WriteError\(`)
	codePattern := regexp.MustCompile(`"([a-z_]+)"`)
	codes := make(map[string]bool)
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		text := string(source)
		for _, match := range callPattern.FindAllStringIndex(text, -1) {
			end := min(match[1]+400, len(text))
			window := text[match[1]:end]
			if code := codePattern.FindStringSubmatch(window); code != nil {
				codes[code[1]] = true
			}
		}
		if strings.Contains(text, "WriteFieldErrors(") {
			codes["validation_failed"] = true
		}
	}
	return codes
}

// documentedErrorCodes reads the codes from the error table of one API
// reference. The table rows look like "| `code` | 400 | ... |".
func documentedErrorCodes(t *testing.T, path string) map[string]bool {
	t.Helper()
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	rowPattern := regexp.MustCompile("(?m)^\\|\\s*`([a-z_]+)`\\s*\\|")
	codes := make(map[string]bool)
	for _, match := range rowPattern.FindAllStringSubmatch(string(source), -1) {
		codes[match[1]] = true
	}
	return codes
}

// TestDocumentedErrorCodes keeps the error table honest in both directions: an
// undocumented code cannot ship, and a documented code that no handler emits is
// a lie the docs would keep telling.
func TestDocumentedErrorCodes(t *testing.T) {
	emitted := emittedErrorCodes(t)
	if len(emitted) == 0 {
		t.Fatal("no error codes found in the api sources")
	}
	for _, locale := range []string{"en", "zh"} {
		path := filepath.Join("..", "docs", "content", locale, "usage", "api.md")
		documented := documentedErrorCodes(t, path)
		if len(documented) == 0 {
			t.Fatalf("%s has no documented error codes", path)
		}
		var undocumented, unused []string
		for code := range emitted {
			if !documented[code] {
				undocumented = append(undocumented, code)
			}
		}
		for code := range documented {
			if !emitted[code] {
				unused = append(unused, code)
			}
		}
		sort.Strings(undocumented)
		sort.Strings(unused)
		if len(undocumented) > 0 {
			t.Errorf("%s does not document these emitted codes: %v", path, undocumented)
		}
		if len(unused) > 0 {
			t.Errorf("%s documents codes that no handler emits: %v", path, unused)
		}
	}
}
