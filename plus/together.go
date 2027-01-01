// SPDX-License-Identifier: MIT

package plus

import (
	"context"
	"errors"
	"fmt"

	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// What this package needs to know of a type or of a data block can be asked for in two
// ways: by its own id, or with all others in the object that has them. The first keeps a
// reply small, whatever the size of the program, and two CPUs are reported to answer it
// for types over TLS. The second is what the clients that browse a whole program do, and
// what the recorded replies are answers to.
//
// So each is asked for by its id. When the CPU refuses that, and nothing of the kind was
// given by its id in this session, all are asked for: once in a call. What is not in that
// reply, or not understood in it, is then asked for by its id, like everything when there
// is no such reply. So a CPU that gives some by their ids and refuses others loses nothing
// by the second way, and a call never has more than these two requests on top of one for
// each object: one for the access level, and one for all.
//
// The second way is not taken
//
//   - after a refusal at AccessNone, where that is the answer and nothing goes around it,
//   - after a reply that cannot be read, and after the end of ctx or of the session,
//   - a second time in a call, whatever came.

// way is how a CPU gives the objects of one kind, as far as a session knows that.
type way uint8

const (
	unknownWay way = iota
	alone          // it gave one by its id, or all together are too large
	together       // it refused one by its id, and gave it with all others
)

// kindOf is a kind of object that can be asked for in both ways.
type kindOf uint8

const (
	ofTypes  kindOf = iota // the types, in the container of all types
	ofBlocks               // the data blocks with their names, in the program
	kindsOf
)

// containers has the object with all of a kind, the limit for a reply with it, and the
// attributes that are asked for.
var containers = [kindsOf]struct {
	what  string
	id    uint32
	limit int
	attrs []uint32
}{
	ofTypes:  {"types", wire.TypesID, maxTypesMessage, nil},
	ofBlocks: {"blocks", wire.ProgramID, maxBrowseMessage, []uint32{wire.AttrName, wire.AttrNumber}},
}

func (s *Session) way(k kindOf) way {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ways[k]
}

// learn notes how the CPU gives a kind. A CPU that gives one by its id does so.
func (s *Session) learn(k kindOf, w way) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ways[k] != alone {
		s.ways[k] = w
	}
}

// tooLarge notes that all of a kind are too large to come together, so that they are not
// sent again and again for nothing. why is added to the refusals of later calls.
func (s *Session) tooLarge(k kindOf, why error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ways[k], s.whyAlone[k] = alone, why
}

func (s *Session) why(k kindOf) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.whyAlone[k]
}

// asked is what a call has of one kind. It is not kept for another call: the program
// may be another one by then.
type asked struct {
	done bool                    // all were asked for
	all  map[uint32]*wire.Object // nil without a reply that has them
	err  error                   // why there is none, unless the CPU refused that too
}

// one returns the object id of a kind, or a problem that concerns this object only, or
// the err that ends the call.
func (b *browser) one(ctx context.Context, k kindOf, id uint32) (o wire.Object, problem, err error) {
	have := &b.asked[k]
	if !have.done && b.s.way(k) == together {
		if err := b.askAll(ctx, k); err != nil {
			return o, nil, err
		}
	}
	if o, err := have.get(k, id); err == nil {
		return o, nil, nil
	}

	objects, problem := b.explore(ctx, id, containers[k].attrs...)
	if problem == nil {
		o, problem = theOne(objects, k, id)
	} else if !b.goesOn(problem) {
		return o, nil, problem
	}
	if !isRefusal(problem) {
		if have.all == nil { // otherwise it gives some in each way
			b.s.learn(k, alone)
		}
		return o, problem, nil
	}
	refusal := problem
	if !have.done && b.s.way(k) != alone {
		needed, err := b.needsLogin(ctx, refusal)
		if err != nil {
			return o, nil, err
		}
		if needed {
			return o, refusal, nil
		}
		if err := b.askAll(ctx, k); err != nil {
			return o, nil, &endedError{b.s.endOr(ctx, err), refusal}
		}
		if o, err := have.get(k, id); err == nil {
			b.s.learn(k, together)
			return o, nil, nil
		}
	}
	return o, b.beside(k, id, refusal), nil
}

// beside adds to the refusal of one object what is known of it from the other way.
func (b *browser) beside(k kindOf, id uint32, refusal error) error {
	have := b.asked[k]
	why := have.err
	if why == nil {
		why = b.s.why(k)
	}
	switch {
	case have.all != nil:
		if _, listed := have.all[id]; !listed && isArea(id) {
			return fmt.Errorf("the CPU lists no type for this area, which may have no tags: %w", refusal)
		}
		_, err := have.get(k, id)
		return fmt.Errorf("%w; and %w", refusal, err)
	case why != nil:
		return fmt.Errorf("%w; and for all %s: %w", refusal, containers[k].what, why)
	}
	return refusal
}

// errNotAsked is the error of a request for all of a kind that was not sent, because the
// session knew by then that they are too large.
var errNotAsked = errors.New("not asked for")

// askAll asks for all objects of a kind, unless they turned out to be too large while it
// waited for its turn. Its error ends the call.
func (b *browser) askAll(ctx context.Context, k kindOf) error {
	have, in := &b.asked[k], containers[k]
	have.done = true
	b.whole = &k
	objects, err := b.explore(ctx, in.id, in.attrs...)
	b.whole = nil
	if errors.Is(err, errNotAsked) {
		return nil // beside says why
	}
	if err == nil {
		have.all, err = inside(objects, k)
	}
	b.s.log.Debug("s7commplus: asked for all at once", "what", in.what, "found", len(have.all), "error", err)
	switch {
	case err == nil:
	case !b.goesOn(err):
		return err
	case isRefusal(err): // it may answer in another way by now
		b.s.learn(k, unknownWay)
	default:
		have.err = err
		if errors.Is(err, ErrLimit) {
			b.s.tooLarge(k, err)
		}
	}
	return nil
}

// inside returns the objects that are directly in the container of a kind, by their
// ids. One that came more than once is nil.
func inside(objects []wire.Object, k kindOf) (map[uint32]*wire.Object, error) {
	in := containers[k]
	if len(objects) == 0 || objects[0].ID != in.id {
		return nil, fmt.Errorf("%w: a reply for all %s without object %d, which has them", ErrProtocol, in.what, in.id)
	}
	all := map[uint32]*wire.Object{}
	for i := 1; i < len(objects); i++ {
		o := &objects[i]
		if o.Depth == 0 {
			return nil, fmt.Errorf("%w: object 0x%08X beside all %s", ErrProtocol, o.ID, in.what)
		}
		if o.Depth > 1 {
			continue
		}
		if _, twice := all[o.ID]; twice {
			o = nil
		}
		all[objects[i].ID] = o
	}
	return all, nil
}

// get returns the object id of all of a kind.
func (a *asked) get(k kindOf, id uint32) (wire.Object, error) {
	o, ok := a.all[id]
	switch {
	case !ok:
		return wire.Object{}, fmt.Errorf("%w: no object 0x%08X among all %s", ErrProtocol, id, containers[k].what)
	case o == nil:
		return wire.Object{}, fmt.Errorf("%w: object 0x%08X twice among all %s", ErrProtocol, id, containers[k].what)
	}
	return *o, check(*o, k)
}

// theOne returns the object id of a reply for it.
func theOne(objects []wire.Object, k kindOf, id uint32) (wire.Object, error) {
	if k == ofTypes {
		return typeIn(objects, id)
	}
	if len(objects) == 0 || objects[0].ID != id {
		return wire.Object{}, changed("no data block 0x%08X in the reply for it", id)
	}
	return objects[0], check(objects[0], k)
}

// check says what is wrong with o as an object of a kind.
func check(o wire.Object, k kindOf) error {
	if k == ofTypes {
		return checkType(o)
	}
	if o.Err != nil {
		return readError(o.Err)
	}
	return nil
}
