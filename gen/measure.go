// SPDX-License-Identifier: MIT

package gen

import (
	"errors"
	"fmt"
	"iter"
	"slices"

	"github.com/otfabric/go-s7comm/internal/plctype"
	"github.com/otfabric/go-s7comm/project"
)

// measures has where parts lie, as the layouts of data blocks have it. The code gets
// its offsets from here, and no rule of alignment is written a second time.
type measures struct {
	p       *project.Project
	members map[*project.Member]project.Offset // from the start of its structure
	steps   map[*project.Type][]project.Offset // from an element to the next, for each dimension
}

var errMeasure = errors.New("gen: a layout does not agree with its declaration")

// block measures a data block of type t from its values. Each of them is compared:
// one in another place than the measures say is an error.
func (m *measures) block(name string, t *project.Type, values iter.Seq[project.Placed]) error {
	next, stop := iter.Pull(values)
	defer stop()
	start, err := m.typ(t, next)
	if err == nil && start != 0 {
		err = fmt.Errorf("it starts at %s", start)
	}
	if v, more := next(); err == nil && more {
		err = fmt.Errorf("it also has %s", v.Path)
	}
	if err != nil {
		return fmt.Errorf("%w: %s: %w", errMeasure, quoted(name), err)
	}
	return nil
}

// typ takes the values of one t, and returns where it starts.
func (m *measures) typ(t *project.Type, next func() (project.Placed, bool)) (project.Offset, error) {
	first, err := m.element(t, next)
	if err != nil || len(t.Dimensions) == 0 {
		return first, err
	}
	// Elements come with the last index counting first. The element that is each
	// apart from the first one in one dimension only gives the step of that one.
	each := make([]int, len(t.Dimensions))
	count := 1
	for i := len(each) - 1; i >= 0; i-- {
		each[i] = count
		count *= t.Dimensions[i].High - t.Dimensions[i].Low + 1
	}
	steps := make([]project.Offset, len(each))
	for n := 1; n < count; n++ {
		at, err := m.element(t, next)
		if err != nil {
			return 0, err
		}
		want, rest := first, n
		for i, e := range each {
			if n == e {
				steps[i] = at - first
			}
			want += steps[i] * project.Offset(rest/e)
			rest %= e
		}
		if at != want {
			return 0, fmt.Errorf("element %d of an array is at %s and not at %s", n, at, want)
		}
	}
	if known, ok := m.steps[t]; ok && !slices.Equal(known, steps) {
		return 0, fmt.Errorf("an array has the steps %s and %s", known, steps)
	}
	m.steps[t] = steps
	return first, nil
}

// element is typ for one element of an array, or a t that is none.
func (m *measures) element(t *project.Type, next func() (project.Placed, bool)) (project.Offset, error) {
	if t.Kind == project.KindStruct || t.Kind == project.KindUser {
		start := project.Offset(0)
		ms := membersOf(m.p, t)
		for i := range ms {
			at, err := m.typ(&ms[i].Type, next)
			if err != nil {
				return 0, err
			}
			if i == 0 {
				start = at
			}
			if known, ok := m.members[&ms[i]]; ok && known != at-start {
				return 0, fmt.Errorf("the member %s is at %s and at %s of its structure", quoted(ms[i].Name), known, at-start)
			}
			m.members[&ms[i]] = at - start
		}
		return start, nil
	}
	v, ok := next()
	if !ok {
		return 0, fmt.Errorf("there is no value for a %s", t.Name)
	}
	if e, known := plctype.Lookup(v.Type); !known || e.Size != v.Size || v.Type.Name != t.Name || v.Type.Length != t.Length {
		return 0, fmt.Errorf("%s is a %s of %d bytes and no %s", v.Path, plctype.Text(v.Type), v.Size, t.Name)
	}
	return v.Offset, nil
}

func membersOf(p *project.Project, t *project.Type) []project.Member {
	if t.Kind == project.KindUser {
		if u := p.Type(t.Name); u != nil {
			return u.Members
		}
	}
	return t.Members
}
