// SPDX-License-Identifier: MIT

package gen

import (
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/project"
)

// Code that is no Go is never given, whatever made it.
func TestNoGo(t *testing.T) {
	g := &generator{p: &project.Project{}, left: DefaultSize}
	g.values.WriteString("}")
	if code, err := g.source(Options{Package: "plc", Size: DefaultSize}); code != nil || err == nil || !strings.Contains(err.Error(), "the code is no Go") {
		t.Error(code, err)
	}
}

// A name in a comment or an error is one line, and not longer than somebody reads.
func TestQuoted(t *testing.T) {
	for name, want := range map[string]string{
		"Motor": "Motor", "": `""`, "a\nb": `"a\nb"`, "a\u202eb": `"a\u202eb"`,
		strings.Repeat("a", 200):        strings.Repeat("a", 200),
		strings.Repeat("a", 201):        strings.Repeat("a", 200) + "…",
		strings.Repeat("a", 199) + "éé": strings.Repeat("a", 199) + "…",
	} {
		if got := quoted(name); got != want {
			t.Errorf("%q: %q", name, got)
		}
	}
}
