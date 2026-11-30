package vdcm

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// jsonTags returns every json tag name declared in the DTO files.
func jsonTags(t *testing.T, files ...string) []string {
	t.Helper()
	fset := token.NewFileSet()
	seen := map[string]bool{}
	for _, f := range files {
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			field, ok := n.(*ast.Field)
			if !ok || field.Tag == nil {
				return true
			}
			tag := reflect.StructTag(strings.Trim(field.Tag.Value, "`")).Get("json")
			if name := strings.Split(tag, ",")[0]; name != "" && name != "-" {
				seen[name] = true
			}
			return true
		})
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// The package README lists every vDCM field the adapter reads (task M1-03).
// A field added to a DTO without a README entry fails this test.
func TestReadmeListsEveryFieldRead(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	text := regexp.MustCompile("(?s)```.*?```").ReplaceAllString(string(b), "")
	mentioned := map[string]bool{}
	for _, m := range regexp.MustCompile("`([^`\n]+)`").FindAllStringSubmatch(text, -1) {
		for _, part := range regexp.MustCompile(`[.\[\]/ ,()]+`).Split(m[1], -1) {
			mentioned[part] = true
		}
	}
	for _, tag := range jsonTags(t, "dto.go", "device.go") {
		if !mentioned[tag] {
			t.Errorf("json field %q is read by the adapter but not listed in README.md", tag)
		}
	}
}
