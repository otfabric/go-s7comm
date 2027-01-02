// SPDX-License-Identifier: MIT

package typed

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"github.com/otfabric/go-s7comm/plus"
)

// Values are the outcomes for bound names: a value for each, or the reason why there is none.
// ReadOnly.From takes them out.
type Values struct {
	bound   *Bound
	results map[int]plus.Result
}

// Result returns what package plus gave for a name: the value in its form, the error, and
// whether it was put together from parts that are not of one moment. ok is false when the
// Values do not have the name.
// The value is a copy.
func (v Values) Result(name Readable) (r plus.Result, ok bool) {
	n := described(name)
	if n == nil {
		return r, false
	}
	r, ok = v.of(n)
	r.Value = copied(r.Value)
	return r, ok
}

// copied returns a value of package plus that shares no slice with v.
func copied(v any) any {
	from := reflect.ValueOf(v)
	if from.Kind() != reflect.Slice { // also nil
		return v
	}
	into := reflect.MakeSlice(from.Type(), from.Len(), from.Len())
	reflect.Copy(into, from)
	switch from.Type().Elem().Kind() {
	case reflect.Slice:
		for i := range into.Len() {
			into.Index(i).Set(reflect.ValueOf(copied(into.Index(i).Interface())))
		}
	case reflect.Struct:
		if s, ok := into.Interface().(plus.Structure); ok {
			for i := range s {
				s[i].Value = copied(s[i].Value)
			}
		}
	}
	return into.Interface()
}

func (v Values) of(n *name) (r plus.Result, ok bool) {
	if v.bound == nil || n.err != nil {
		return r, false
	}
	i, ok := v.bound.at[n.key()]
	if ok {
		r, ok = v.results[i]
	}
	return r, ok
}

// From returns the value of the name, which is a copy. The error is ErrAbsent when v does not
// have the name, and otherwise that of the plus.Result. Then the value is the zero T: one
// with some parts of a structure or an array and without others is never given.
func (r ReadOnly[T]) From(v Values) (T, error) {
	var zero, value T
	if r.n == nil {
		return zero, fmt.Errorf("%w: it has none", ErrAbsent)
	}
	got, ok := v.of(r.n)
	if !ok {
		return zero, fmt.Errorf("%w: %q", ErrAbsent, r.n.text)
	}
	err := got.Err
	if err == nil {
		err = r.n.plan.set(reflect.ValueOf(&value).Elem(), got.Value)
	}
	if err != nil {
		return zero, fmt.Errorf("%q: %w", r.n.text, err)
	}
	return value, nil
}

// all has the results for all variables, or nothing when there are none.
func (b *Bound) all(results []plus.Result) Values {
	v := Values{b, map[int]plus.Result{}}
	for i, r := range results {
		v.results[i] = r
	}
	return v
}

// Read reads the bound names in one call of plus.Session.Read, with all that is written there:
// the values are not of one moment, and each name has its own error. An error of Read is that
// of the session, and can come with values. Without a session, or a Bound, it matches
// plus.ErrConfig.
func (b *Bound) Read(ctx context.Context, s *plus.Session) (Values, error) {
	if err := b.with(s); err != nil {
		return Values{}, err
	}
	results, err := s.Read(ctx, b.variables...)
	return b.all(results), err
}

// with returns an error when there is nothing to ask for or nobody to ask, such as after an
// error that was not looked at.
func (b *Bound) with(s *plus.Session) error {
	switch {
	case b == nil:
		return fmt.Errorf("typed: %w: no Bound: look at the error of Bind", plus.ErrConfig)
	case s == nil:
		return fmt.Errorf("typed: %w: no Session: look at the error of Dial", plus.ErrConfig)
	}
	return nil
}

// Round is one round of Poll. See plus.PollRound.
type Round struct {
	Began  time.Time
	Missed int
	Values Values
}

// Poll reads the bound names again and again with plus.Session.Poll, with all that is written
// there, and calls report with every round.
func (b *Bound) Poll(ctx context.Context, s *plus.Session, config plus.PollConfig, report func(Round) error) error {
	if err := b.with(s); err != nil {
		return err
	}
	if report == nil {
		return s.Poll(ctx, b.variables, config, nil) // refuses it
	}
	return s.Poll(ctx, b.variables, config, func(r plus.PollRound) error {
		return report(b.round(r))
	})
}

func (b *Bound) round(r plus.PollRound) Round { return Round{r.Began, r.Missed, b.all(r.Results)} }

// Update is what a subscription has to tell. See plus.Update.
type Update struct {
	// Values has the names with another outcome than before, and the first Update has all.
	// For every other name ReadOnly.From gives ErrAbsent.
	Values   Values
	Missed   uint64
	Dropped  int
	Received time.Time
	CPUTime  time.Time
}

// Subscription is a plus.Subscription to the bound names. Call Close in every case. A zero
// Subscription, or nil, is one that has ended.
type Subscription struct {
	u     *plus.Subscription
	bound *Bound
}

// Subscribe asks the CPU to send the values of the bound names when they change, with
// plus.Session.Subscribe and all that is written there. The error matches plus.ErrUnsupported
// when a name is read by its parts, such as a structure, a DTL or an array of Bool: name
// the elements and members that are wanted with Part, and bind those.
func (b *Bound) Subscribe(ctx context.Context, s *plus.Session, config plus.SubscribeConfig) (*Subscription, error) {
	if err := b.with(s); err != nil {
		return nil, err
	}
	u, err := s.Subscribe(ctx, config, b.variables...)
	if err != nil {
		return nil, err
	}
	return &Subscription{u, b}, nil
}

// Next waits for the next update. See plus.Subscription.Next.
func (s *Subscription) Next(ctx context.Context) (Update, error) {
	if s == nil || s.u == nil {
		return Update{}, plus.ErrSubscriptionClosed
	}
	u, err := s.u.Next(ctx)
	if err != nil {
		return Update{}, err
	}
	return s.bound.update(u), nil
}

func (b *Bound) update(u plus.Update) Update {
	v := Values{b, map[int]plus.Result{}}
	for _, c := range u.Changes {
		v.results[c.Index] = c.Result
	}
	return Update{v, u.Missed, u.Dropped, u.Received, u.CPUTime}
}

// LastReceived is that of plus.Subscription.
func (s *Subscription) LastReceived() time.Time {
	if s == nil || s.u == nil {
		return time.Time{}
	}
	return s.u.LastReceived()
}

// Close ends the subscription and has the CPU delete it. See plus.Subscription.Close.
func (s *Subscription) Close() error {
	if s == nil || s.u == nil {
		return nil
	}
	return s.u.Close()
}
