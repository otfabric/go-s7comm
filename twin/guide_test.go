// SPDX-License-Identifier: MIT

package twin_test

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/otfabric/go-s7comm/twin"
)

// The code in the guide is that of examples which run, or at least compile, and the guide has
// every kind of fault.
func TestGuide(t *testing.T) {
	b, err := os.ReadFile("../docs/guides/test-without-a-plc.md")
	if err != nil {
		t.Fatal(err)
	}
	guide := string(b)
	blocks := regexp.MustCompile("(?s)<!-- (\\S+) -->\n```\\w*\n(.*?)\n```").FindAllStringSubmatch(guide, -1)
	if len(blocks) != 6 || strings.Count(guide, "<!--") != len(blocks) {
		t.Errorf("%d blocks that name a file", len(blocks))
	}
	for _, x := range blocks {
		if source, err := os.ReadFile("../" + x[1]); err != nil || !strings.Contains(string(source), x[2]) {
			t.Errorf("%s does not have this (%v):\n%s", x[1], err, x[2])
		}
	}
	for k := twin.FaultRefuse; k <= twin.FaultStopState; k++ {
		if !strings.Contains(guide, "\n| `"+k.String()+"` | `Fault") {
			t.Errorf("the table does not have %q", k)
		}
	}
}
