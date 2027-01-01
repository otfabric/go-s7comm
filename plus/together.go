// SPDX-License-Identifier: MIT

package plus

import (
	"context"
	"fmt"

	"github.com/otfabric/go-s7comm/plus/internal/wire"
)

// What this package needs to know of a type or of a data block can be asked for in two
// ways: by its own id, or with all others in the object that has them. The first keeps a
// reply small, whatever the size of the program, and two CPUs are reported to answer it
// for types over TLS. The second is what the clients that browse a whole program do, and
// what the recorded replies are answers to.
//
// So each is asked for by itself. When the CPU refuses that, and nothing of the kind was
// given by itself in this session, all are asked for: once in a call. It is not done
//
//   - at AccessNone, where the refusal is the answer and nothing goes around it,
//   - after a reply that cannot be read, and after the end of ctx or of the session,
//   - a second time when it fails.

// way is how a CPU gives the objects of one kind, as far as a session knows that.
type way uint8

const (
	unknownWay way = iota
	alone          // it gave one by its id
	together       // it refused one by its id, and gave it with all others
)

// kindOf is a kind of object that can be asked for in both ways.
type kindOf uint8

const (
	ofTypes  kindOf = iota // the types, in the container of all types
	ofBlocks               // the data blocks with their names, in the program
	kindsOf
)

// containers has the object with all of a kind, and the attributes that are asked for.
var containers = [kindsOf]struct {
	what  string
	id    uint32
	attrs []uint32
}{
	ofTypes:  {"types", wire.TypesID, nil},
	ofBlocks: {"blocks", wire.ProgramID, []uint32{wire.AttrName, wire.AttrNumber}},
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

// asked is what a call has of one kind. It is not kept for another call: the program
// may be another one by then.
type asked struct {
	done bool // all were asked for, or that is not to be done
	all  map[uint32]*wire.Object
	err  error // why there is none, when the CPU gives them only together
}

// one returns the object id of a kind, or a problem that concerns this object only, or
// the err that ends the call.
func (b *browser) one(ctx context.Context, k kindOf, id uint32) (o wire.Object, problem, err error) {
	have := &b.asked[k]
	if !have.done && b.s.way(k) == together {
		switch err := b.askAll(ctx, k); {
		case err == nil:
		case !b.goesOn(err):
			return o, nil, err
		case isRefusal(err): // it may answer in another way by now
			b.s.learn(k, unknownWay)
		default:
			have.err = err
		}
	}
	if have.err != nil {
		return o, have.err, nil
	}
	if have.all != nil {
		o, problem = among(have.all, k, id)
		return o, problem, nil
	}

	objects, refusal := b.explore(ctx, id, containers[k].attrs...)
	if refusal != nil && !b.goesOn(refusal) {
		return o, nil, refusal
	}
	if !isRefusal(refusal) {
		b.s.learn(k, alone)
		if refusal != nil {
			return o, refusal, nil
		}
		o, problem = theOne(objects, k, id)
		return o, problem, nil
	}
	if have.done || b.s.way(k) == alone {
		return o, refusal, nil
	}
	if needed, err := b.needsLogin(ctx, refusal); err != nil || needed {
		have.done = true
		return o, refusal, err
	}
	switch err := b.askAll(ctx, k); {
	case err == nil:
		if o, problem = among(have.all, k, id); problem != nil {
			// It may have refused this one because there is none, so this says
			// nothing about the next session.
			return o, fmt.Errorf("%w; and %w", refusal, problem), nil
		}
		b.s.learn(k, together)
		return o, nil, nil
	case !b.goesOn(err):
		return o, nil, fmt.Errorf("%w; before that: %w", b.s.endOr(ctx, err), refusal)
	case isRefusal(err): // the same answer twice
		return o, refusal, nil
	default:
		return o, fmt.Errorf("%w; and for all %s: %w", refusal, containers[k].what, err), nil
	}
}

// askAll asks for all objects of a kind.
func (b *browser) askAll(ctx context.Context, k kindOf) error {
	have, in := &b.asked[k], containers[k]
	have.done = true
	objects, err := b.explore(ctx, in.id, in.attrs...)
	if err == nil {
		have.all, err = inside(objects, k)
	}
	b.s.log.Debug("s7commplus: asked for all at once, because the CPU refused one", "what", in.what, "found", len(have.all), "error", err)
	return err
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

// among returns the object id of all of a kind.
func among(all map[uint32]*wire.Object, k kindOf, id uint32) (wire.Object, error) {
	o, ok := all[id]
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
