// SPDX-License-Identifier: MIT

// Package report is the command plus-report: it makes what a report from a controller
// needs. The report is meant to be made public, so it has no name, no address and no value
// of a project.
package report

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"time"

	"github.com/otfabric/go-s7comm/plus"
)

// What Run returns, for the program to exit with.
const (
	ExitOK     = 0 // the report is complete, also when the CPU refused something
	ExitFailed = 1 // no session, or it ended early: the report says where
	ExitUsage  = 2 // nothing was sent
)

const warning = `NOT FOR A CONTROLLER IN PRODUCTION. Only for one that you are allowed to test, and that controls nothing.
The project of module plus has not tested it with a physical CPU yet: your report helps. This command only reads.
It does create a session in the CPU and delete it, and asks for the names and types as fast as the CPU answers.
`

const usage = `plus-report opens a session with an S7-1200 or S7-1500 over S7commPlus, reads which blocks and tags
the CPU lists, and prints what a report about it needs. It prints no names, addresses or values.

  plus-report -address 192.0.2.10 -ca authority.pem
  plus-report -address 192.0.2.10 -pin <SHA-256 of the certificate of the CPU>

It ends with 0 when it could read the lists, 1 when it could not, and 2 when it was called in a wrong way.

`

// session is the part of plus.Session that a report needs. It has no function that reads
// a value.
type session interface {
	Info() plus.Info
	Access(ctx context.Context) (plus.Access, error)
	Browse(ctx context.Context) (*plus.Program, error)
	Err() error
	Close() error
}

type dialer func(ctx context.Context, address string, cfg plus.Config) (session, error)

func dial(ctx context.Context, address string, cfg plus.Config) (session, error) {
	s, err := plus.Dial(ctx, address, cfg)
	if err != nil {
		return nil, err // and not a session that is a nil *plus.Session
	}
	return s, nil
}

// Run is the command with the arguments args. It writes the report to out, and what is
// for the person who calls it to notes.
func Run(ctx context.Context, args []string, out, notes io.Writer) int {
	return run(ctx, args, out, notes, dial)
}

func run(ctx context.Context, args []string, out, notes io.Writer, dial dialer) int {
	flags := flag.NewFlagSet("plus-report", flag.ContinueOnError)
	// What package flag says of a mistake repeats it, and a mistake can be the name of a
	// host: an option without its minus, or an address where a time belongs.
	flags.SetOutput(io.Discard)
	address := flags.String("address", "", "the `host` of the CPU, or host:port")
	ca := flags.String("ca", "", "a PEM `file` with the certificate authority of the TIA Portal project")
	pin := flags.String("pin", "", "in place of -ca: the `SHA-256` of the certificate of the CPU, 64 hexadecimal digits")
	limit := flags.Duration("timeout", 5*time.Minute, "the most `time` for all of it")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = io.WriteString(notes, usage)
			flags.SetOutput(notes)
			flags.PrintDefaults()
			return ExitOK
		}
		_, _ = io.WriteString(notes, "plus-report: an option is not known, has no value, or has one that it cannot take; -h has the options\n")
		return ExitUsage
	}
	cfg, problem := config(*ca, *pin)
	switch {
	case flags.NArg() > 0:
		problem = "there are arguments that belong to no option"
	case *address == "":
		problem = "-address is missing"
	}
	if problem != "" {
		_, _ = fmt.Fprintf(notes, "plus-report: %s; -h has the options\n", problem)
		return ExitUsage
	}
	_, _ = io.WriteString(notes, warning)

	ctx, cancel := context.WithTimeout(ctx, *limit)
	defer cancel()
	_, _ = fmt.Fprintf(out, "module plus %s, %s %s/%s\n", version(), runtime.Version(), runtime.GOOS, runtime.GOARCH)
	s, err := dial(ctx, *address, cfg)
	if err != nil {
		_, _ = fmt.Fprintf(out, "no session: %s\n", text(err))
		return ExitFailed
	}
	complete := describe(ctx, out, s)
	ended, closed := s.Err(), s.Close()
	// Browse can give what it has beside the error of a context, with the session still open,
	// and the context can also end while Close waits for the CPU.
	if err := ctx.Err(); err != nil {
		complete = false
		_, _ = fmt.Fprintf(out, "not complete, the command was ended early: %s\n", text(err))
	}
	if ended != nil {
		complete = false
		_, _ = fmt.Fprintf(out, "the session ended early: %s\n", text(ended))
	}
	_, _ = fmt.Fprintf(out, "closed, error: %s\n", text(closed))
	if !complete {
		return ExitFailed
	}
	return ExitOK
}

// config has one way to check the certificate, or says what is wrong with the options. It
// repeats neither of them: a path can have a name in it.
func config(ca, pin string) (cfg plus.Config, problem string) {
	switch {
	case (ca == "") == (pin == ""):
		return cfg, "give -ca or -pin, and not both: the certificate of the CPU is always checked"
	case pin != "":
		digest, err := hex.DecodeString(pin)
		if err != nil || len(digest) != sha256.Size {
			return cfg, "-pin is not 64 hexadecimal digits"
		}
		cfg.PinnedSHA256 = [][sha256.Size]byte{[sha256.Size]byte(digest)}
		return cfg, ""
	}
	pem, err := os.ReadFile(ca)
	if err != nil {
		return cfg, "the file of -ca cannot be read: " + text(err)
	}
	cfg.RootCAs = x509.NewCertPool()
	if !cfg.RootCAs.AppendCertsFromPEM(pem) {
		return cfg, "the file of -ca has no certificate in the form PEM that can be read"
	}
	return cfg, ""
}

// version is that of module plus in this program.
func version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "of an unknown version"
}

// deviceForm is how the CPUs of the public recordings name themselves. Of such a text the
// order number and the firmware are known to be just that.
var deviceForm = regexp.MustCompile(`^[0-9]{1,3};(6[A-Z]{2}[0-9] [0-9]{3}-[0-9][A-Z]{2}[0-9]{2}-[0-9][A-Z]{2}[0-9]) *;(V[0-9]{1,2}(?:\.[0-9]{1,3}){1,2})$`)

// device says what CPU it is. The text comes from the CPU, which can put anything in it, such
// as the name of a plant or a serial number: in any other form it is left out.
func device(s string) string {
	if m := deviceForm.FindStringSubmatch(s); m != nil {
		return m[1] + ", firmware " + m[2]
	}
	return "it does not name itself in the known form, and the text is left out because there may be a name in it"
}

// describe writes what CPU it is, its access level, how many blocks of each class
// and tags it listed, and each reason why something is missing. It browses once, with a
// request for each data block and each type. It reports whether the CPU gave the lists.
func describe(ctx context.Context, out io.Writer, s session) bool {
	info := s.Info()
	_, _ = fmt.Fprintf(out, "CPU: %s\n%s, certificate checked: %t\n", device(info.Device), tls.VersionName(info.TLSVersion), info.CertificateChecked)
	access, err := s.Access(ctx)
	_, _ = fmt.Fprintf(out, "access level: %s, number %d, error: %s\n", access, access.Number, text(err))

	began := time.Now()
	program, err := s.Browse(ctx)
	_, _ = fmt.Fprintf(out, "browsed in %s, error: %s\n", time.Since(began).Round(time.Millisecond), text(err))
	if program == nil {
		return false
	}
	count, reasons, seen := map[string]int{}, map[string]int{}, map[*plus.Type]bool{}
	reason := func(err error) {
		if err != nil {
			reasons[text(err)]++
		}
	}
	var walk func(*plus.Type)
	walk = func(t *plus.Type) {
		if t == nil || seen[t] {
			return
		}
		seen[t] = true
		for _, m := range t.Members {
			reason(m.Err)
			walk(m.Struct)
		}
	}
	for _, block := range program.Blocks {
		count[block.Class.String()]++
		reason(block.Err)
		walk(block.Type)
	}
	for _, area := range program.Areas {
		if area.Type != nil {
			count["tag of "+area.Name] += len(area.Type.Members) // module plus gives the name
		}
		reason(area.Err)
		walk(area.Type)
	}
	for _, what := range slices.Sorted(maps.Keys(count)) {
		_, _ = fmt.Fprintf(out, "listed: %d × %s\n", count[what], what)
	}
	for _, why := range slices.Sorted(maps.Keys(reasons)) {
		_, _ = fmt.Fprintf(out, "not complete, %d ×: %s\n", reasons[why], why)
	}
	return true
}
