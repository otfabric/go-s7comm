// SPDX-License-Identifier: MIT

package project

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ManifestFormat is the value of "format" in a manifest.
const ManifestFormat = "s7-manifest/1"

// Manifest says what source files do not: the CPU family, the numbers of data
// blocks and, as TIA Portal shows them, sizes and offsets. A person writes it.
type Manifest struct {
	Name   string          `json:"name"`   // of the file
	Source string          `json:"source"` // where the numbers come from, in words
	Family Family          `json:"family"`
	Blocks []ManifestBlock `json:"blocks"`
}

// ManifestBlock is a data block in a manifest.
type ManifestBlock struct {
	Name    string        `json:"name"`
	Number  int           `json:"number,omitempty"` // 0 when it is not given
	Size    int           `json:"size,omitempty"`   // in bytes; 0 when it is not given
	Offsets []GivenOffset `json:"offsets,omitempty"`
	Pos     Position      `json:"pos"`
}

// GivenOffset is the offset of a member from the start of the block.
type GivenOffset struct {
	Path   string   `json:"path"` // as in StartValue
	Offset Offset   `json:"offset"`
	Pos    Position `json:"pos"`

	steps []step
}

func (b *ManifestBlock) fail(kind error, format string, args ...any) error {
	return &Error{Pos: b.Pos, Text: fmt.Sprintf(format, args...), Err: kind}
}

// ReadManifest reads a manifest, a JSON file:
//
//	{
//	  "format": "s7-manifest/1",
//	  "source": "offset column of the block editor, TIA Portal V18",
//	  "family": "S7-1500",
//	  "blocks": {
//	    "Motor": {"number": 12, "size": 8, "offsets": {"Speed": "0.0", "Axis[1].Ready": "4.1"}}
//	  }
//	}
//
// Everything but format, source, family and blocks can be left out. An offset is a
// byte, a point and a bit, counted from the start of the block. A key that is not
// known, and one that is there twice, are errors. An error matches ErrManifest or
// ErrLimit.
func ReadManifest(in Input) (*Manifest, error) {
	r := &manifestReader{name: in.Name, data: in.Data, line: 1}
	if len(in.Data) > MaxBytes {
		return nil, r.fail(ErrLimit, "more than %d bytes", MaxBytes)
	}
	if !utf8.Valid(in.Data) {
		return nil, r.fail(ErrManifest, "the text is not UTF-8")
	}
	r.data = bytes.TrimPrefix(in.Data, []byte("\uFEFF"))
	r.dec = json.NewDecoder(bytes.NewReader(r.data))
	r.dec.UseNumber()
	m := &Manifest{Name: in.Name}
	format := ""
	err := r.object(func(key string) (err error) {
		switch key {
		case "format":
			format, err = r.text()
		case "source":
			m.Source, err = r.text()
		case "family":
			var family string
			family, err = r.text()
			m.Family = Family(family)
			if lacking[m.Family] == nil && err == nil {
				err = r.fail(ErrManifest, "family %q is not one of S7-300, S7-400, S7-1200 and S7-1500", cut(family))
			}
		case "blocks":
			err = r.object(func(name string) error {
				b := ManifestBlock{Name: name, Pos: r.pos()}
				err := r.block(&b)
				m.Blocks = append(m.Blocks, b)
				return err
			})
		default:
			err = r.unknown(key)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if _, err := r.dec.Token(); !errors.Is(err, io.EOF) {
		return nil, r.fail(ErrManifest, "something after the end")
	}
	switch {
	case format != ManifestFormat:
		return nil, r.fail(ErrManifest, "format %q is not %q", cut(format), ManifestFormat)
	case strings.TrimSpace(m.Source) == "":
		return nil, r.fail(ErrManifest, "no source: say where the numbers come from")
	case m.Family == "":
		return nil, r.fail(ErrManifest, "no family")
	}
	return m, nil
}

type manifestReader struct {
	name  string
	data  []byte
	dec   *json.Decoder
	line  int
	seen  int // bytes whose lines are counted
	parts int
}

// pos returns the line of the last token.
func (r *manifestReader) pos() Position {
	if r.dec != nil {
		at := int(r.dec.InputOffset())
		r.line += bytes.Count(r.data[r.seen:at], []byte("\n"))
		r.seen = at
	}
	return Position{Source: r.name, Line: r.line}
}

func (r *manifestReader) fail(kind error, format string, args ...any) error {
	return &Error{Pos: r.pos(), Text: fmt.Sprintf(format, args...), Err: kind}
}

func (r *manifestReader) unknown(key string) error {
	return r.fail(ErrManifest, "%q is not known here", cut(key))
}

func (r *manifestReader) token() (json.Token, error) {
	t, err := r.dec.Token()
	if err != nil {
		return nil, r.fail(ErrManifest, "%v", err)
	}
	return t, nil
}

// object reads an object and calls each after every key, to read its value.
func (r *manifestReader) object(each func(key string) error) error {
	t, err := r.token()
	if err != nil {
		return err
	}
	if t != json.Delim('{') {
		return r.fail(ErrManifest, "an object expected")
	}
	seen := map[string]bool{}
	for r.dec.More() {
		if t, err = r.token(); err != nil {
			return err
		}
		key, _ := t.(string) // the decoder takes nothing else for a key
		if r.parts++; r.parts > MaxParts {
			return r.fail(ErrLimit, "more than %d entries", MaxParts)
		}
		if seen[fold(key)] {
			return r.fail(ErrManifest, "%q is there twice", cut(key))
		}
		seen[fold(key)] = true
		if err := each(key); err != nil {
			return err
		}
	}
	_, err = r.token()
	return err
}

func (r *manifestReader) text() (string, error) {
	t, err := r.token()
	if err != nil {
		return "", err
	}
	s, ok := t.(string)
	if !ok {
		return "", r.fail(ErrManifest, "a text expected")
	}
	return s, nil
}

func (r *manifestReader) number(most int) (int, error) {
	t, err := r.token()
	if err != nil {
		return 0, err
	}
	text, _ := t.(json.Number)
	n, err := strconv.Atoi(string(text))
	if err != nil || n < 1 || n > most {
		return 0, r.fail(ErrManifest, "a number from 1 to %d expected", most)
	}
	return n, nil
}

func (r *manifestReader) block(b *ManifestBlock) error {
	return r.object(func(key string) (err error) {
		switch key {
		case "number":
			b.Number, err = r.number(65535)
		case "size":
			b.Size, err = r.number(MaxBlockBytes)
		case "offsets":
			err = r.object(func(path string) error {
				o := GivenOffset{Path: path, Pos: r.pos()}
				text, err := r.text()
				if err != nil {
					return err
				}
				if o.Offset, err = ParseOffset(text); err != nil {
					return r.fail(ErrManifest, "%v", err)
				}
				b.Offsets = append(b.Offsets, o)
				return nil
			})
		default:
			err = r.unknown(key)
		}
		return err
	})
}

// ParseOffset reads an offset as TIA Portal shows it, such as 4.1.
func ParseOffset(s string) (Offset, error) {
	byteText, bitText, ok := strings.Cut(s, ".")
	at, err := strconv.ParseUint(byteText, 10, 16)
	bit, errBit := strconv.ParseUint(bitText, 10, 3)
	if !ok || err != nil || errBit != nil || len(byteText) > 5 || len(bitText) > 1 {
		return 0, fmt.Errorf("offset %q is not a byte, a point and a bit", cut(s))
	}
	return Offset(at*8 + bit), nil
}

// of returns what the manifest has for a block, and checks that all its blocks are
// in the project: a name with a mistake would otherwise go unseen.
func (m *Manifest) of(p *Project, b *DataBlock) (given ManifestBlock, err error) {
	if m == nil {
		return given, nil
	}
	seen, numbers := map[string]bool{}, map[int]string{}
	for i := range p.Blocks {
		if n := p.Blocks[i].Number; p.numbers[n] == 1 {
			numbers[n] = p.Blocks[i].Name
		}
	}
	for i := range m.Blocks {
		mb := &m.Blocks[i]
		switch other := numbers[mb.Number]; {
		case p.Block(mb.Name) == nil:
			return given, mb.fail(ErrManifest, "no data block %q in the project", cut(mb.Name))
		case seen[fold(mb.Name)]:
			return given, mb.fail(ErrManifest, "%q is there twice", cut(mb.Name))
		case mb.Number != 0 && p.Block(mb.Name).Number != 0 && p.Block(mb.Name).Number != mb.Number:
			return given, mb.fail(ErrConflict, "%q has the number %d in the manifest and %d in the project", cut(mb.Name), mb.Number, p.Block(mb.Name).Number)
		case mb.Number != 0 && other != "" && fold(other) != fold(mb.Name):
			return given, mb.fail(ErrManifest, "%q and %q have the number %d", cut(other), cut(mb.Name), mb.Number)
		}
		seen[fold(mb.Name)], numbers[mb.Number] = true, mb.Name
		if fold(mb.Name) == fold(b.Name) {
			given = *mb
		}
	}
	return given, nil
}

// offsets returns the offsets that are given, by their folded path. Each has to
// lead to something in the block.
func (b *ManifestBlock) offsets(p *Project, of *DataBlock) (map[string]GivenOffset, error) {
	out := make(map[string]GivenOffset, len(b.Offsets))
	ix := index{}
	for _, o := range b.Offsets {
		r := &reader{scanner: scanner{src: o.Path, line: 1}, most: limits{parts: MaxParts}}
		path, steps, _, err := r.path()
		if err != nil || r.peek().kind != tokEOF {
			return nil, &Error{Pos: o.Pos, Err: ErrManifest, Text: fmt.Sprintf("%q is not the path of a member", cut(o.Path))}
		}
		if _, ok := p.find(ix, of.typ(), steps); !ok {
			return nil, &Error{Pos: o.Pos, Err: ErrManifest, Text: fmt.Sprintf("%q has no %s", of.Name, cut(path))}
		}
		if _, ok := out[fold(path)]; ok {
			return nil, &Error{Pos: o.Pos, Err: ErrManifest, Text: fmt.Sprintf("%s is there twice", cut(path))}
		}
		o.steps = steps
		out[fold(path)] = o
	}
	return out, nil
}
