// SPDX-License-Identifier: MIT

package plus

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
)

// The report has what is asked for, and nothing of the project: it is meant to be made
// public.
func TestReport(t *testing.T) {
	p := ints(2)
	p.names[1], p.names[7] = "SecretRecipe", "SecretLine"
	p.level = levelReply(1)
	s := opened(t, slow(), p.serve)
	var out bytes.Buffer
	ReportExample(t.Context(), &out, s)
	text := regexp.MustCompile(`browsed in \S+,`).ReplaceAllString(out.String(), "browsed in TIME,")
	for _, want := range []string{
		"CPU: \"" + testDevice + "\"\nTLS 1.3, certificate checked: true\n",
		"access level: full access, number 1, error: <nil>\n",
		"browsed in TIME, error: <nil>\n",
		"listed: 2 × data block\n",
		"not complete, 5 ×: the CPU refused Explore",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q", want)
		}
	}
	for _, unwanted := range []string{"Secret", "m0", "m1", "127.0.0.1"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("%q is in the report", unwanted)
		}
	}
	t.Log(text)
	_ = s.Close()

	out.Reset()
	ReportExample(t.Context(), &out, s) // the session has ended
	if text := out.String(); strings.Count(text, ": session closed\n") != 2 || strings.Contains(text, "listed") {
		t.Errorf("a session that has ended:\n%s", text)
	}
}
