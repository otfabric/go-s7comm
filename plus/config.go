// SPDX-License-Identifier: MIT

package plus

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"
)

// Defaults of Config.
const (
	DefaultOpenTimeout  = 10 * time.Second
	DefaultCloseTimeout = 2 * time.Second
	DefaultKeepAlive    = 30 * time.Second
)

// Config says how to open a session. It must have exactly one of RootCAs,
// PinnedSHA256 and InsecureAcceptAnyCertificate.
type Config struct {
	// RootCAs has the certificate authority of the TIA Portal project. The
	// certificate of the CPU must be issued by it, be valid now, and be for
	// ServerName.
	RootCAs *x509.CertPool

	// ServerName is the name or the IP address that the certificate must be
	// for. Dial takes the host of its address when it is empty. Only for
	// RootCAs.
	ServerName string

	// PinnedSHA256 has the SHA-256 digests of the certificates to accept, each
	// over the whole certificate in DER form. Neither the name nor the dates in
	// a pinned certificate are checked.
	PinnedSHA256 [][sha256.Size]byte

	// InsecureAcceptAnyCertificate accepts whatever certificate is presented.
	// The connection is then encrypted, but with whom is not known: anyone
	// between this program and the CPU can read and change everything.
	InsecureAcceptAnyCertificate bool

	// OpenTimeout bounds Dial and Open, together with their context.
	// 0 is DefaultOpenTimeout.
	OpenTimeout time.Duration

	// CloseTimeout bounds Close. 0 is DefaultCloseTimeout.
	CloseTimeout time.Duration

	// KeepAlive is the time without traffic after which TCP asks whether the
	// CPU is still there. A connection whose CPU has gone ends about 30 s after
	// that. 0 is DefaultKeepAlive, a negative value leaves the connection as it
	// is. It has no effect on a connection given to Open that is not a
	// *net.TCPConn.
	KeepAlive time.Duration

	// Logger receives debug messages, and a warning when certificates are not
	// checked. Nil logs nothing.
	Logger *slog.Logger
}

var errPin = errors.New("its digest is not one of the pinned ones")

// check fills in the defaults.
func (c Config) check() (Config, error) {
	ways := 0
	for _, set := range []bool{c.RootCAs != nil, len(c.PinnedSHA256) > 0, c.InsecureAcceptAnyCertificate} {
		if set {
			ways++
		}
	}
	switch {
	case ways == 0:
		return c, fmt.Errorf("s7commplus: %w: no way to check the certificate of the CPU: set RootCAs or PinnedSHA256", ErrConfig)
	case ways > 1:
		return c, fmt.Errorf("s7commplus: %w: more than one of RootCAs, PinnedSHA256 and InsecureAcceptAnyCertificate", ErrConfig)
	case c.RootCAs != nil && c.ServerName == "":
		return c, fmt.Errorf("s7commplus: %w: RootCAs without a ServerName", ErrConfig)
	case c.RootCAs == nil && c.ServerName != "":
		return c, fmt.Errorf("s7commplus: %w: ServerName without RootCAs would not be checked", ErrConfig)
	case slices.Contains(c.PinnedSHA256, [sha256.Size]byte{}):
		return c, fmt.Errorf("s7commplus: %w: a pinned digest is all zeros", ErrConfig)
	case c.OpenTimeout < 0 || c.CloseTimeout < 0:
		return c, fmt.Errorf("s7commplus: %w: negative timeout", ErrConfig)
	}
	if c.OpenTimeout == 0 {
		c.OpenTimeout = DefaultOpenTimeout
	}
	if c.CloseTimeout == 0 {
		c.CloseTimeout = DefaultCloseTimeout
	}
	if c.KeepAlive == 0 {
		c.KeepAlive = DefaultKeepAlive
	}
	if c.Logger == nil {
		c.Logger = slog.New(slog.DiscardHandler)
	}
	return c, nil
}

// tls returns the TLS configuration for a checked Config.
func (c Config) tls() *tls.Config {
	t := &tls.Config{
		MinVersion: tls.VersionTLS13,
		// Other clients report that CPUs reset a connection that offers a group
		// they do not know, and the default of Go has such groups.
		CurvePreferences:       []tls.CurveID{tls.X25519, tls.CurveP256},
		SessionTicketsDisabled: true,
	}
	if c.RootCAs != nil {
		t.RootCAs, t.ServerName = c.RootCAs, c.ServerName
		return t
	}
	// crypto/tls checks nothing then, so VerifyConnection has to.
	t.InsecureSkipVerify = true
	pins := slices.Clone(c.PinnedSHA256)
	acceptAny := c.InsecureAcceptAnyCertificate
	t.VerifyConnection = func(state tls.ConnectionState) error {
		cert := state.PeerCertificates[0] // crypto/tls refuses a server without one
		if acceptAny || slices.Contains(pins, sha256.Sum256(cert.Raw)) {
			return nil
		}
		return newCertificateError(cert, errPin)
	}
	return t
}

func newCertificateError(cert *x509.Certificate, err error) *CertificateError {
	return &CertificateError{Certificate: cert, SHA256: sha256.Sum256(cert.Raw), Err: err}
}
