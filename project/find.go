// SPDX-License-Identifier: MIT

package project

import (
	"errors"
	"fmt"
	"sync"
)

// ErrName: no value has the name.
var ErrName = errors.New("no value of that name")

// Names finds values of data blocks by their full names. Its methods may be called by
// several goroutines.
type Names struct {
	layouts map[string]*Layout // by the folded name of the block

	mu      sync.Mutex
	members index // it grows with the lists of members that a name led through
}

// NamesOf returns the names of the values that these layouts have a place for. The layouts
// are of one project.
func NamesOf(layouts ...*Layout) *Names {
	n := &Names{layouts: make(map[string]*Layout, len(layouts)), members: index{}}
	for _, l := range layouts {
		if l.placed {
			n.layouts[fold(l.b.Name)] = l
		}
	}
	return n
}

// Find returns the value with a full name, such as Motor.Axis[1].Speed or
// "Motor data".Speed, and the layout that has it. Upper and lower case are the same, as in
// TIA Portal. Placed.Path is the path in the data block; Start, From and Retain are empty.
// The error matches ErrName, also for a name of a data block, a structure or an array, which
// are more than one value.
func (n *Names) Find(name string) (*Layout, Placed, error) {
	bad := func(why string) (*Layout, Placed, error) {
		return nil, Placed{}, fmt.Errorf("%w: %q: %s", ErrName, cut(name), why)
	}
	if len(name) > MaxText {
		return bad("it is too long")
	}
	r := &reader{scanner: scanner{src: name, line: 1}, most: limits{parts: MaxParts}}
	path, steps, _, err := r.path()
	if err != nil || r.peek().kind != tokEOF || steps[0].name == "" {
		return bad("a name is like Motor.Axis[1].Speed, with quotation marks around a part that has other characters")
	}
	l := n.layouts[fold(steps[0].name)]
	if l == nil {
		return bad("no data block of that name has a place")
	}
	path = path[len(appendName(nil, steps[0].name)):]
	steps = steps[1:]
	n.mu.Lock()
	defer n.mu.Unlock()
	t, m, ok := l.p.find(n.members, l.b.typ(), steps)
	switch {
	case !ok:
		return bad("the data block has no such member or element")
	case len(t.Dimensions) > 0 || t.Kind == KindStruct || t.Kind == KindUser:
		return bad("it is more than one value")
	}
	if len(path) > 0 && path[0] == '.' {
		path = path[1:]
	}
	return l, Placed{Variable: Variable{Path: path, Type: t, Member: m}, Offset: l.p.locate(n.members, l.b, l.in, steps), Size: t.Size()}, nil
}
