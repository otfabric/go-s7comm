// SPDX-License-Identifier: MIT

package plus

import (
	"context"
	"errors"
	"fmt"

	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// AccessLevel is what a CPU allows without a login, as far as that is understood.
// The zero value is none of the levels.
type AccessLevel string

// The access levels. Siemens documents four, with the numbers 1 to 4, in "Security
// with SIMATIC controller" (entry 77431846, 2016). That the number a CPU sends is
// one of these is known from public implementations only.
const (
	// AccessFull is level 1, no protection.
	AccessFull AccessLevel = "full access"
	// AccessRead is level 2, write protection: only read access without a password.
	AccessRead AccessLevel = "read access"
	// AccessHMI is level 3, write and read protection: HMI access and the reading of
	// diagnostic data only, without a password.
	AccessHMI AccessLevel = "HMI access"
	// AccessNone is level 4, complete protection: not even HMI access without a
	// password. Browse and Read need HMI access.
	AccessNone AccessLevel = "no access"
	// AccessUnknown is any other number. 0 is one of them: CPUs are said to
	// send it, but no document says what it means. Take it for no permission.
	AccessUnknown AccessLevel = "unknown access level"
)

// Access is the access level that a CPU advertises for a session.
//
// It is about authorization in the CPU, and says nothing about the connection:
// Info has what is known about TLS and the certificate. In the same way, a
// certificate that was checked says who the CPU is, and not what it allows.
type Access struct {
	Level AccessLevel
	// Number is the number that the CPU sent, whatever the level is.
	Number uint32
}

func (a Access) String() string {
	switch a.Level {
	case "":
		return "no access level known"
	case AccessUnknown:
		return fmt.Sprintf("%s %d", a.Level, a.Number)
	}
	return string(a.Level)
}

func accessOf(number uint32) Access {
	level := AccessUnknown
	switch number {
	case 1:
		level = AccessFull
	case 2:
		level = AccessRead
	case 3:
		level = AccessHMI
	case 4:
		level = AccessNone
	}
	return Access{Level: level, Number: number}
}

// Access asks the CPU which access level it has for this session. It reads
// nothing else, and gives no access: this package does not log in.
//
// The level is what the CPU advertises at that moment. It is no proof of what
// the CPU allows, which it may decide for each request, and it is not that of
// another session. A number that is not understood is AccessUnknown, with no
// error. When the CPU refuses the request or answers with something else than a
// level, the error matches ErrNoAccessLevel, and Access is the zero value.
func (s *Session) Access(ctx context.Context) (Access, error) {
	a, err := newBrowser(s).access(ctx)
	if err != nil {
		return Access{}, s.failed(ctx, "access level", err)
	}
	return a, nil
}

func (b *browser) access(ctx context.Context) (Access, error) {
	payload, err := b.read(ctx, wire.FuncGetVarSubStreamed, wire.ReadAccessLevel)
	if err == nil {
		var number uint32
		if number, err = wire.DecodeAccessLevel(payload); err == nil {
			return accessOf(number), nil
		}
		err = readError(err)
	}
	if b.goesOn(err) {
		err = fmt.Errorf("%w: %w", ErrNoAccessLevel, err)
	}
	return Access{}, err
}

// needsLogin is called with a reason why nothing came. It asks for the access level,
// and returns ErrAuthenticationRequired with the reason when that says so. It returns
// nil when the level is another one, is not understood or cannot be had, and an error
// when nothing can go on.
func (b *browser) needsLogin(ctx context.Context, reason error) error {
	a, err := b.access(ctx)
	switch {
	case err == nil && a.Level == AccessNone:
		return fmt.Errorf("%w: %w", ErrAuthenticationRequired, reason)
	case err != nil && !b.goesOn(err):
		return err
	}
	return nil
}

func isRefusal(err error) bool {
	refused := (*RefusedError)(nil)
	return errors.As(err, &refused)
}

// nothing returns the reason why Browse has nothing, when err or every type in p
// says that the CPU refuses or lists nothing. Otherwise it returns nil.
func (p *Program) nothing(err error) (reason error) {
	if isRefusal(err) || errors.Is(err, ErrNoBlocks) {
		return err
	}
	if err != nil {
		return nil
	}
	found := false
	see := func(t *Type, err error) {
		found = found || t != nil
		if reason == nil && isRefusal(err) {
			reason = err
		}
	}
	for _, b := range p.Blocks {
		see(b.Type, b.Err)
	}
	for _, a := range p.Areas {
		see(a.Type, a.Err)
	}
	if found {
		return nil
	}
	return reason
}

// noValue is the same for Read.
func noValue(results []Result) (reason error) {
	for _, r := range results {
		if r.Err == nil {
			return nil
		}
		if reason == nil && isRefusal(r.Err) {
			reason = r.Err
		}
	}
	return reason
}
