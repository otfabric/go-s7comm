// SPDX-License-Identifier: MIT

package typed_test

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/plus/internal/cputest"
	"github.com/otfabric/go-s7comm/project"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

func must(err error) {
	if err != nil {
		panic(err)
	}
}

// cpu is a CPU that runs a project.
type cpu struct{ *cputest.CPU }

func newCPU(t testing.TB, from *project.Project) *cpu { return &cpu{cputest.New(t, from)} }

// source reads the project of the kept code, with changes of its text: pairs of old and new.
func source(t testing.TB, changes ...string) *project.Project {
	t.Helper()
	used := make([]bool, len(changes)/2)
	var in []project.Input
	for _, name := range []string{"Pump.xml", "blocks.db", "tags.xml", "types.udt"} {
		b, err := os.ReadFile("../gen/testdata/plant/" + name)
		must(err)
		text := strings.ReplaceAll(string(b), "\r\n", "\n")
		for i := range used {
			if strings.Contains(text, changes[2*i]) {
				used[i], text = true, strings.Replace(text, changes[2*i], changes[2*i+1], 1)
			}
		}
		in = append(in, project.Input{Name: name, Data: []byte(text)})
	}
	if i := slices.Index(used, false); i >= 0 {
		t.Fatalf("the plant has no %q", changes[2*i])
	}
	p, err := project.Read(in...)
	must(err)
	return p
}

// quoted returns a name as package plus takes it.
func quoted(name string) string {
	if strings.ContainsAny(name, ".[") {
		return `"` + name + `"`
	}
	return name
}
