// SPDX-License-Identifier: MIT

package plus

import (
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"fmt"

	"github.com/otfabric/go-cotp"
	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

var (
	// ErrConfig is matched by the error for a Config or a PollConfig that cannot be used.
	// Nothing was sent.
	ErrConfig = errors.New("invalid configuration")

	// ErrTLSNotOffered means that TLS did not start in this attempt: the CPU
	// refused the request for it, or answered the handshake with something that
	// is not TLS. That is all it says. It does not say why, nor what the CPU
	// supports: that may depend on its firmware, project and settings.
	ErrTLSNotOffered = errors.New("the CPU did not start TLS")

	// ErrSessionKey means that the CPU sent a frame of the form that is
	// protected with a session key, which this package does not support. It does
	// not say what else the CPU supports.
	ErrSessionKey = errors.New("the CPU sent a frame protected with a session key, which is not supported")

	// ErrCertificate is matched by every CertificateError.
	ErrCertificate = errors.New("the certificate of the CPU is not accepted")

	// ErrProtocol means that the CPU sent something this package cannot read,
	// or did not expect.
	ErrProtocol = errors.New("unexpected S7commPlus data")

	// ErrLimit means that something is over a limit of this package: a message
	// of the CPU, by its size or its nesting, or what Browse or Read was asked
	// for as a whole.
	ErrLimit = errors.New("a limit of this package is exceeded")

	// ErrNoType means that the CPU names no type for a data block, so that its
	// members are not known. The sources say that it is so for a block that is
	// only in the load memory.
	ErrNoType = errors.New("the CPU names no type for the block")

	// ErrName means that a Program has nothing with the name given to
	// Program.Variable, that more than one thing has it, or that it is not
	// written as the documentation of that method says.
	ErrName = errors.New("no such variable")

	// ErrUnsupported means that a variable exists, and that this package does not
	// read it: there is no good evidence for how its value travels.
	ErrUnsupported = errors.New("reading this variable is not supported")

	// ErrAuthenticationRequired means that the CPU refused, or showed neither a block
	// nor a tag, that nothing good came beside it, and that the CPU advertises a level
	// at which it gives no access without a login: AccessNone. This package does not
	// log in, and tries no other way. It is always beside what the CPU answered, and
	// takes the place of no other error: errors.Is and errors.As find all of them. It
	// is not derived from the code of a refusal, whose meaning is not documented: a
	// refusal by a CPU whose level is another one or not known is a RefusedError alone.
	ErrAuthenticationRequired = errors.New("the CPU advertises no access without a login, and this package does not log in")

	// ErrNoAccessLevel means that the CPU did not say which access level it has: it
	// refused the request, or answered with something that is no level. That is not
	// AccessUnknown, which is a level that the CPU did give.
	ErrNoAccessLevel = errors.New("the CPU reports no access level")

	// ErrEmptyProgram means that Browse found nothing: the CPU listed no block, and
	// no area has a tag. The CPU does not say why. When it refused an area, or this
	// package did not understand one, the first reason of each kind is in the error.
	ErrEmptyProgram = errors.New("the CPU shows no block and no tag")

	// ErrStale means that the CPU does not describe a variable, after its value
	// was read, as it did for Browse, or does not describe it any more. The
	// program was changed, most likely, and the value may be that of something
	// else. It is dropped. Browse again. The check behind it is best effort: a
	// value without ErrStale is no proof that the program is the same. See
	// Session.Read. It ends a subscription. See Subscription.Next.
	ErrStale = errors.New("the CPU no longer describes the variable as it did for Browse")

	// ErrValue means that a value came that is none of the type that Browse
	// found: the CPU sent another type or another number of elements, or something
	// that is no value of the type, such as a Date_And_Time in the month 13.
	ErrValue = errors.New("not a value of the type of the variable")

	// ErrDisconnected means that the connection ended, and not by Close.
	ErrDisconnected = errors.New("the connection to the CPU ended")

	// ErrClosed is the error of a session that Close ended. A session that had
	// ended before keeps its first error.
	ErrClosed = errors.New("session closed")

	// ErrSubscriptionClosed is the error of a subscription that Subscription.Close ended.
	// One that had ended before keeps its first error.
	ErrSubscriptionClosed = errors.New("subscription closed")
)

// Stage is a step in the opening of a session.
type Stage string

// The stages, in their order.
const (
	StageConnect   Stage = "TCP connect"
	StageTransport Stage = "COTP connect"
	StageStartTLS  Stage = "start of TLS"
	StageTLS       Stage = "TLS handshake"
	StageCreate    Stage = "creation of the session"
	StageSetup     Stage = "setup of the session"
)

// OpenError is the error of Dial and Open, except for ErrConfig. When the
// context or Config.OpenTimeout ended the opening, it matches
// context.Canceled or context.DeadlineExceeded.
type OpenError struct {
	Stage Stage
	Err   error
}

func (e *OpenError) Error() string { return fmt.Sprintf("s7commplus: %s: %v", e.Stage, e.Err) }

// Unwrap returns Err.
func (e *OpenError) Unwrap() error { return e.Err }

// RefusedError is an answer of the CPU that refuses a request.
type RefusedError struct {
	// Request is the name of the request, such as CreateObject.
	Request string
	// Return is the return value as the CPU sent it. The low 16 bits are a
	// signed code. The meaning of the codes is not documented. For a variable of a
	// subscription it is a single octet, and no such code.
	Return uint64
}

func (e *RefusedError) Error() string {
	return fmt.Sprintf("the CPU refused %s with return value %s", e.Request, wire.ReturnValue(e.Return))
}

// CertificateError says why the certificate of the CPU was not accepted.
type CertificateError struct {
	// Certificate is what the CPU presented. Nothing about it is verified.
	Certificate *x509.Certificate
	// SHA256 is its digest, in the form of Config.PinnedSHA256. Compare it with
	// the certificate in the project before you pin it: a digest that is copied
	// from this error accepts whoever answered.
	SHA256 [sha256.Size]byte
	// Err is the reason.
	Err error
}

func (e *CertificateError) Error() string {
	return fmt.Sprintf("%v: %v (SHA-256 %x)", ErrCertificate, e.Err, e.SHA256)
}

// Unwrap returns ErrCertificate and Err.
func (e *CertificateError) Unwrap() []error { return []error{ErrCertificate, e.Err} }

// readError puts the error of a read from the CPU in one of the classes above.
func readError(err error) error {
	switch {
	case errors.Is(err, wire.ErrProtectedFrame):
		return ErrSessionKey
	case errors.Is(err, wire.ErrLimit), errors.Is(err, cotp.ErrTSDUTooLarge):
		return fmt.Errorf("%w: %w", ErrLimit, err)
	case errors.Is(err, wire.ErrMalformed), errors.Is(err, wire.ErrUnsupported):
		return fmt.Errorf("%w: %w", ErrProtocol, err)
	}
	return fmt.Errorf("%w: %w", ErrDisconnected, err)
}
