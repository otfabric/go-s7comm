// SPDX-License-Identifier: MIT

package plus

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// What a CPU listed, how much of it is known, and which part is not. An empty list is
// never more than an empty list.
func TestListingThreeKinds(t *testing.T) {
	const unreadable = "00 00000219 05 a2"
	tags := map[uint32][]decl{}
	for _, a := range areas {
		tags[a.kind] = nil
	}
	motor := map[uint32][]decl{0x90030000: {{name: "Motor", id: 9, typ: 1}}}
	for a := range tags {
		if motor[a] == nil {
			motor[a] = nil
		}
	}
	tests := map[string]struct {
		blocks       bool // one data block, with a member
		types        map[uint32][]decl
		request      string // the one with the reply
		reply        string
		blocksAre    Listing
		tagsAre      Listing
		want         error  // in the partial one; nil is a refusal
		part         string // the text that names the part
		browseFailed bool
	}{
		"all of it":                  {blocks: true, types: motor, blocksAre: ListingFull, tagsAre: ListingFull},
		"tags only":                  {types: motor, blocksAre: ListingEmpty, tagsAre: ListingFull},
		"blocks only":                {blocks: true, types: tags, blocksAre: ListingFull, tagsAre: ListingEmpty},
		"nothing":                    {types: tags, blocksAre: ListingEmpty, tagsAre: ListingEmpty, browseFailed: true},
		"a block refused":            {blocks: true, types: motor, request: "92000001", reply: refused, blocksAre: ListingPartial, tagsAre: ListingFull, part: `data block "D1": `},
		"a block not understood":     {blocks: true, types: motor, request: "92000001", reply: unreadable, blocksAre: ListingPartial, tagsAre: ListingFull, want: ErrProtocol, part: `data block "D1": `},
		"an area refused":            {blocks: true, types: motor, request: "90010000", reply: refused, blocksAre: ListingFull, tagsAre: ListingPartial, part: "inputs: "},
		"an area not understood":     {blocks: true, types: motor, request: "90010000", reply: unreadable, blocksAre: ListingFull, tagsAre: ListingPartial, want: ErrProtocol, part: "inputs: "},
		"tags only, an area refused": {types: motor, request: "90010000", reply: refused, blocksAre: ListingEmpty, tagsAre: ListingPartial, part: "inputs: "},
		"no block, an area refused":  {types: tags, request: "90010000", reply: refused, blocksAre: ListingEmpty, tagsAre: ListingPartial, part: "inputs: ", browseFailed: true},
	}
	for name, tt := range tests {
		for of, level := range levels {
			p := &plant{level: level.reply}
			if tt.blocks {
				p = oneBlock(decl{name: "x", id: 9, typ: 5})
				p.level = level.reply
			}
			own := p.types
			p.types = map[uint32][]decl{}
			for id, d := range own {
				p.types[id] = d
			}
			for id, d := range tt.types {
				p.types[id] = d
			}
			p.answered = func(request, payload string) string {
				if request == tt.request {
					return tt.reply
				}
				return payload
			}
			program, err := opened(t, slow(), p.serve).Browse(t.Context())
			if (err != nil) != tt.browseFailed {
				t.Fatalf("%s, %s: %v", name, of, err)
			}
			blocks, inBlocks := program.ListedBlocks()
			found, inTags := program.ListedTags()
			if blocks != tt.blocksAre || found != tt.tagsAre || (inBlocks != nil) != (blocks == ListingPartial) || (inTags != nil) != (found == ListingPartial) {
				t.Errorf("%s, %s: blocks: %s, %v; tags: %s, %v", name, of, blocks, inBlocks, found, inTags)
			}
			partial := errors.Join(inBlocks, inTags)
			if tt.part == "" {
				continue
			}
			if !strings.HasPrefix(partial.Error(), tt.part) || tt.want != nil && !errors.Is(partial, tt.want) || isRefusal(partial) != (tt.want == nil) {
				t.Errorf("%s, %s: %v", name, of, partial)
			}
		}
	}
}

// The parts of a block are its members, and those of the structures in it.
func TestListingMembers(t *testing.T) {
	refusal, unclear := &RefusedError{}, errors.New("not understood")
	inner := &Type{Members: []Member{{Name: "good"}, {Name: "bad", Err: unclear}}}
	outer := &Type{Members: []Member{{Name: "a", Struct: inner}, {Name: "b", Struct: inner}, {Name: "c", Err: refusal}}}
	p := &Program{
		Blocks: []Block{{Class: ClassDataBlock, Name: "D1", Type: outer}, {Class: ClassDataBlock, Name: "D2", Type: outer}},
		Areas:  []Area{{Name: "inputs", Type: &Type{Members: []Member{{Name: "tag", Struct: outer}}}}},
	}
	for of, listed := range map[string]func() (Listing, error){`data block "D1"`: p.ListedBlocks, `inputs, member "tag"`: p.ListedTags} {
		got, err := listed()
		want := fmt.Sprintf("%s, member \"a\", member \"bad\": %v\n%s, member \"c\": %v", of, unclear, of, refusal)
		if got != ListingPartial || !errors.Is(err, unclear) || !isRefusal(err) || err.Error() != want {
			t.Errorf("%s, %v; want %s", got, err, want)
		}
	}
}

// Code has no interface here, and that is no missing part.
func TestListingCode(t *testing.T) {
	p := &Program{Blocks: []Block{{Class: ClassFunctionBlock, Name: "F"}}}
	if got, err := p.ListedBlocks(); got != ListingFull || err != nil {
		t.Error(got, err)
	}
}

// The text stays small, and errors.Is finds the last part as well as the first.
func TestListingManyParts(t *testing.T) {
	last := errors.New("the last")
	long := strings.Repeat("n", 1<<16)
	members := slices.Repeat([]Member{{Name: long, Err: ErrProtocol}}, 5000)
	members[len(members)-1].Err = last
	p := &Program{Blocks: []Block{{Class: ClassDataBlock, Name: long, Type: &Type{Members: members}}}}
	got, err := p.ListedBlocks()
	if got != ListingPartial || !errors.Is(err, last) || !errors.Is(err, ErrProtocol) {
		t.Fatal(got)
	}
	if parts := err.(interface{ Unwrap() []error }).Unwrap(); len(parts) != 5000 || parts[4999] != last {
		t.Errorf("%d parts; those without a name in the text are to be as they came", len(parts))
	}
	text := err.Error()
	if len(text) > maxNamedParts*(2*maxPartName+200) || !strings.HasSuffix(text, "\nand 4900 more") || strings.Count(text, "\n") != maxNamedParts {
		t.Errorf("%d octets: ...%s", len(text), text[max(0, len(text)-100):])
	}
	p.Blocks[0].Type.Members = members[:maxNamedParts]
	if _, err = p.ListedBlocks(); strings.Contains(err.Error(), "more") {
		t.Error("speaks of more parts, and has none")
	}
}
