//go:build interop

// SPDX-License-Identifier: MIT

package interop

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/internal/report"
)

// The command plus-report against the test server, with each of the two ways to check its
// certificate. The names that Browse finds there are not in what it writes.
func TestReport(t *testing.T) {
	s := startServer(t, true)
	ca := filepath.Join(t.TempDir(), "authority.pem")
	if err := os.WriteFile(ca, []byte(s.Certificate), 0o600); err != nil {
		t.Fatal(err)
	}
	session, err := plus.Dial(t.Context(), s.Address, plus.Config{RootCAs: s.Roots, OpenTimeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	program, err := session.Browse(t.Context())
	if err != nil || len(program.Blocks) == 0 {
		t.Fatal(program, err)
	}
	if err := session.Close(); err != nil {
		t.Error(err)
	}
	for _, args := range [][]string{{"-ca", ca}, {"-pin", hex.EncodeToString(s.Pin[:])}} {
		var out, notes bytes.Buffer
		if code := report.Run(t.Context(), append(args, "-address", s.Address), &out, &notes); code != report.ExitOK {
			t.Errorf("%s: it ends with %d\n%s%s", args[0], code, &notes, &out)
		}
		for _, want := range []string{"CPU: 6ES7 512-1DK01-0AB0, firmware V2.9\nTLS 1.3, certificate checked: true\n", ", error: none\nlisted: ", "\nclosed, error: none\n"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%s: no %q in\n%s", args[0], want, &out)
			}
		}
		for _, block := range program.Blocks {
			if strings.Contains(out.String(), block.Name) {
				t.Errorf("%s: the name %q is in\n%s", args[0], block.Name, &out)
			}
		}
		t.Log(out.String())
	}
}
