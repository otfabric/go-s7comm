// SPDX-License-Identifier: MIT

package report

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"syscall"

	"github.com/otfabric/go-cotp"
	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// text says what an error is, for a report that everybody can read.
//
// The text of an error can have the name of a certificate authority in it, names and
// addresses of a certificate, the name of a host, or an address of the network. So an
// error is written as it is only when it comes from this module alone, whose texts have
// none of these. Of any other one there are the parts that are known, in fixed words, and
// the type of what is not known.
//
// It is for the errors of a session and for the field Err of what Browse gives, and not
// for those of Program.Variable and Program.ListedBlocks: they name blocks and members.
func text(err error) string {
	if err == nil {
		return "none"
	}
	var parts []string
	walk(err, func(part string) {
		if !slices.Contains(parts, part) {
			parts = append(parts, part)
		}
	})
	return strings.Join(parts, "; ")
}

// own are the ends of an error that this module made, with nothing of others in it. Not
// ErrConfig, which can have the address, nor ErrName.
var own = []error{
	plus.ErrTLSNotOffered, plus.ErrSessionKey, plus.ErrProtocol, plus.ErrLimit, plus.ErrNoType, plus.ErrUnsupported,
	plus.ErrAuthenticationRequired, plus.ErrNoAccessLevel, plus.ErrEmptyProgram, plus.ErrDisconnected, plus.ErrClosed,
	wire.ErrMalformed, wire.ErrUnsupported, wire.ErrLimit, wire.ErrProtectedFrame,
}

// fixed are errors of others whose text is always the same.
var fixed = []error{
	io.EOF, io.ErrUnexpectedEOF, context.Canceled, context.DeadlineExceeded, os.ErrDeadlineExceeded, net.ErrClosed,
	plus.ErrConfig,
	cotp.ErrDisconnected, cotp.ErrClosed, cotp.ErrHandshake, cotp.ErrTSDUTooLarge, cotp.ErrEmptyTSDU, cotp.ErrIncompleteTSDU,
}

// under returns what err wraps.
func under(err error) []error {
	switch e := err.(type) {
	case interface{ Unwrap() []error }:
		return e.Unwrap()
	case interface{ Unwrap() error }:
		if next := e.Unwrap(); next != nil {
			return []error{next}
		}
	}
	return nil
}

func isOwn(err error) bool {
	if _, ok := err.(*plus.RefusedError); ok || slices.Contains(own, err) {
		return true
	}
	next := under(err)
	return len(next) > 0 && !slices.ContainsFunc(next, func(err error) bool { return !isOwn(err) })
}

func walk(err error, add func(string)) {
	if isOwn(err) {
		add(err.Error())
		return
	}
	switch e := err.(type) {
	case *plus.OpenError:
		add("stopped in the stage " + string(e.Stage))
	case *plus.CertificateError:
		add(plus.ErrCertificate.Error() + ": " + certificate(e.Err))
		return
	case *net.DNSError:
		if e.IsNotFound {
			add("the name of the host was not found")
		} else {
			add("the name of the host could not be looked up")
		}
		return
	case *net.OpError:
		if e.Op == "remote error" || e.Op == "local error" { // an alert of TLS, by crypto/tls
			add(e.Op + ": " + e.Err.Error())
			return
		}
	case syscall.Errno, *cotp.RejectionError, *cotp.UnexpectedTPDUError:
		add(err.Error())
		return
	case tls.RecordHeaderError:
		add(e.Msg)
		return
	}
	next := under(err)
	for _, err := range next {
		walk(err, add)
	}
	if len(next) > 0 {
		return
	}
	if slices.Contains(fixed, err) {
		add(err.Error())
		return
	}
	// What crypto/tls says is in fixed words, up to the text of another error after a colon,
	// which can be one of crypto/x509.
	if what, ok := strings.CutPrefix(err.Error(), "tls: "); ok {
		what, rest, _ := strings.Cut(what, ":")
		if add("tls: " + what); rest == "" {
			return
		}
	}
	add(unknown(err))
}

func unknown(err error) string {
	return fmt.Sprintf("an error of type %T, whose text is left out because there may be a name in it", err)
}

// certificate says why a certificate was not accepted.
func certificate(err error) string {
	var (
		authority x509.UnknownAuthorityError
		host      x509.HostnameError
		invalid   x509.CertificateInvalidError
	)
	switch {
	case errors.As(err, &authority):
		return "it is not from the certificate authority that was given"
	case errors.As(err, &host):
		if c := host.Certificate; len(c.DNSNames)+len(c.IPAddresses) == 0 {
			return "there is no name and no address in it to compare with the one that was given"
		}
		return "it is for another name or address than the one that was given"
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired:
		return "it has expired, or is not valid yet, by the clock of this computer"
	case errors.As(err, &invalid):
		return fmt.Sprintf("it is not valid, for reason %d of crypto/x509", invalid.Reason)
	case err.Error() == "its digest is not one of the pinned ones": // of module plus
		return "it is not the pinned one"
	}
	return unknown(err)
}
