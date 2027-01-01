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
	// password.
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

// needsLogin is called when the CPU refused, and gave nothing that is good. It asks for
// the access level, and reports whether that says that a login is needed. The answer is
// no when the level is another one, is not understood or cannot be had. The error has
// what ended the call, when nothing can go on, and the refusal beside it. One call of
// Browse or Read asks once.
func (b *browser) needsLogin(ctx context.Context, refusal error) (bool, error) {
	if b.login != nil {
		return *b.login, nil
	}
	needed := false
	b.login = &needed
	a, err := b.access(ctx)
	if err != nil && !b.goesOn(err) {
		return false, fmt.Errorf("%w; before that: %w", b.s.endOr(ctx, err), refusal)
	}
	needed = err == nil && a.Level == AccessNone
	return needed, nil
}

// loginNeeded is a refusal at AccessNone. Both are found in it.
func loginNeeded(refusal error) error {
	return fmt.Errorf("%w: %w", ErrAuthenticationRequired, refusal)
}

func isRefusal(err error) bool {
	refused := (*RefusedError)(nil)
	return errors.As(err, &refused)
}

// isAnswer reports whether err is about something that the CPU did give: it was not
// understood, was too large, or is not what was expected.
func isAnswer(err error) bool {
	return errors.Is(err, ErrStale) || errors.Is(err, ErrValue) || errors.Is(err, ErrProtocol) || errors.Is(err, ErrLimit)
}

// given is what Browse got from the CPU after the list of the blocks.
type given struct {
	types   bool  // at least one type
	unclear error // the first thing that is not understood
	refusal error // the first one
}

// see notes the outcome of a request for a type, or for the number of one.
func (g *given) see(err error) {
	switch {
	case g.unclear == nil && isAnswer(err):
		g.unclear = err
	case g.refusal == nil && isRefusal(err):
		g.refusal = err
	}
}

// askLogin asks for the access level when p has no type because the CPU refused or
// showed nothing. When a login is needed, that goes beside each refusal in p. It is
// also in the error, unless something else came that is in p. err is that of program.
func (b *browser) askLogin(ctx context.Context, p *Program, err error) error {
	reason := err
	switch {
	case err == nil && !b.given.types:
		reason = b.given.refusal
	case !isRefusal(err) && !errors.Is(err, ErrEmptyProgram):
		return err
	}
	if reason == nil {
		return err
	}
	needed, ended := b.needsLogin(ctx, reason)
	if ended != nil {
		return ended
	}
	if !needed {
		return err
	}
	if p != nil {
		for i := range p.Blocks {
			if refusal := p.Blocks[i].Err; isRefusal(refusal) {
				p.Blocks[i].Err = loginNeeded(refusal)
			}
		}
		for i := range p.Areas {
			if refusal := p.Areas[i].Err; isRefusal(refusal) {
				p.Areas[i].Err = loginNeeded(refusal)
			}
		}
	}
	if err == nil && b.given.unclear != nil {
		return nil
	}
	return loginNeeded(reason)
}

// askLogin is the same for Read, when no value is good and at least one was refused.
func (r *reader) askLogin(ctx context.Context) error {
	var first error
	answered := false
	for _, result := range r.results {
		if result.Err == nil {
			return nil
		}
		answered = answered || isAnswer(result.Err)
		if first == nil && isRefusal(result.Err) {
			first = result.Err
		}
	}
	if first == nil {
		return nil
	}
	needed, ended := r.needsLogin(ctx, first)
	if ended != nil || !needed {
		return ended
	}
	for i := range r.results {
		if refusal := r.results[i].Err; isRefusal(refusal) {
			r.results[i].Err = loginNeeded(refusal)
		}
	}
	if answered {
		return nil
	}
	return loginNeeded(first)
}
