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
	// ErrConfig is matched by the error for a Config that cannot be used.
	// Nothing was sent.
	ErrConfig = errors.New("invalid configuration")

	// ErrTLSNotOffered means that the CPU refused to start TLS, or answered the
	// start of TLS with something else. It then offers only the session-key
	// kind of session, or the plain one, which this package does not have. Its
	// answer does not say which of the two.
	ErrTLSNotOffered = errors.New("the CPU does not offer S7commPlus over TLS")

	// ErrSessionKey means that the CPU sent a frame that is protected with a
	// session key: it wants the session-key kind of session.
	ErrSessionKey = errors.New("the CPU asks for a session key, which is not supported")

	// ErrCertificate is matched by every CertificateError.
	ErrCertificate = errors.New("the certificate of the CPU is not accepted")

	// ErrProtocol means that the CPU sent something this package cannot read,
	// or did not expect.
	ErrProtocol = errors.New("unexpected S7commPlus data")

	// ErrLimit means that a message of the CPU is larger, or nested deeper,
	// than this package allows.
	ErrLimit = errors.New("S7commPlus message exceeds a limit")

	// ErrDisconnected means that the connection ended, and not by Close.
	ErrDisconnected = errors.New("the connection to the CPU ended")

	// ErrClosed is the error of a session that Close ended.
	ErrClosed = errors.New("session closed")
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
	// signed code. The meaning of the codes is not documented.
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
	case errors.Is(err, ErrProtocol):
		return err
	}
	return fmt.Errorf("%w: %w", ErrDisconnected, err)
}
