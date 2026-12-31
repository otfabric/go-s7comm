// SPDX-License-Identifier: MIT

// Package gentest compares what generated code reads with what s7-ground-truth says.
// The packages below it are kept code of package gen, which its tests write. The
// values and their bytes come from the file that also made the sources, and not from
// this module.
package gentest

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/client"
	"github.com/otfabric/go-s7comm/internal/gentest/truth"
	"github.com/otfabric/go-s7comm/internal/gentest/truth300"
	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/typed"
)

// Block is a data block of s7-ground-truth and the generated name for it.
type Block struct {
	Block  typed.Block
	Image  []byte // that a controller has
	Values int
	leaves []leaf
	read   func(context.Context, *client.Client) (any, error)
}

type leaf struct {
	Path, Datatype string
	Value          json.RawMessage
	Raw            string `json:"raw_hex"`
	Byte           int    `json:"byte_offset"`
	Bit            int
	Size           int
}

func of[T any](r typed.ReadOnly[T]) Block {
	return Block{Block: r.Block(), read: func(ctx context.Context, c *client.Client) (any, error) { return r.Read(ctx, c) }}
}

// Blocks returns the data blocks with a layout: those for the S7-1200 and S7-1500, and
// those for the S7-300. Some of the second have the numbers of the first. root is the
// directory of the module.
func Blocks(t testing.TB, root string) (new, old []Block) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "testdata/project/s7-ground-truth/expected_values.json"))
	var all struct {
		Blocks []struct {
			Name   string
			Size   int
			Leaves []leaf
		}
	}
	if err == nil {
		err = json.Unmarshal(b, &all)
	}
	if err != nil {
		t.Fatal(err)
	}
	fill := func(blocks []Block) []Block {
		for i := range blocks {
			b := &blocks[i]
			for _, want := range all.Blocks {
				if want.Name == b.Block.Name {
					b.leaves, b.Image, b.Values = want.Leaves, make([]byte, want.Size), len(want.Leaves)
				}
			}
			for _, l := range b.leaves {
				raw, err := hex.DecodeString(l.Raw)
				if err != nil {
					t.Fatal(err)
				}
				if l.Datatype == "BOOL" {
					b.Image[l.Byte] |= raw[0] << l.Bit
				} else {
					copy(b.Image[l.Byte:l.Byte+l.Size], raw)
				}
			}
		}
		return blocks
	}
	return fill([]Block{
			of(truth.ReadOnly), of(truth.DataBlock2), of(truth.GTElementaryStd), of(truth.GTElementary1500Std), of(truth.GTStringStd), of(truth.GTCharStd),
			of(truth.GTUnicodeStd), of(truth.GTTimeStd), of(truth.GTTime1500Std), of(truth.GTArrayStd), of(truth.GTStructStd), of(truth.GTUdtDbStd), of(truth.GTScratchStd),
			of(truth.GTSysTypesStd),
		}), fill([]Block{
			of(truth300.ReadOnly300), of(truth300.DataBlock2_300), of(truth300.GTElementary300Std), of(truth300.GTString300Std), of(truth300.GTChar300Std), of(truth300.GTUnicode300Std),
			of(truth300.GTTime300Std), of(truth300.GTTime1500_300Std), of(truth300.GTArray300Std), of(truth300.GTStruct300Std), of(truth300.GTScratch300Std),
		})
}

// Without returns the data block of a controller that does not know the values whose path has
// this end: their bytes are zero, and Compare leaves them out.
func (b Block) Without(end string) Block {
	b.Image = bytes.Clone(b.Image)
	b.leaves = slices.DeleteFunc(slices.Clone(b.leaves), func(l leaf) bool {
		found := strings.HasSuffix(l.Path, end)
		if found {
			clear(b.Image[l.Byte : l.Byte+l.Size])
		}
		return found
	})
	b.Values = len(b.leaves)
	return b
}

// Source is a project with its manifest.
type Source struct {
	Project  *project.Project
	Manifest *project.Manifest
}

// Projects returns the projects of which Blocks has the data blocks: the sources of
// s7-ground-truth for the S7-1500, and those for the S7-300. root is the directory of the
// module.
func Projects(root string) (current, old Source, err error) {
	const sources = "testdata/project/s7-ground-truth/sources/"
	current, err1 := Load(root, "gen/testdata/truth.json", sources+"*.db", sources+"*.udt", sources+"*.scl")
	old, err2 := Load(root, "gen/testdata/truth300.json", sources+"s7-300/*.db", sources+"s7-300/*.udt")
	return current, old, errors.Join(err1, err2)
}

// Load reads a manifest and the sources that the patterns name. All names are from root on.
func Load(root, manifest string, patterns ...string) (s Source, err error) {
	var in []project.Input
	for _, pattern := range append([]string{manifest}, patterns...) {
		names, _ := filepath.Glob(filepath.Join(root, pattern))
		if len(names) == 0 {
			return s, fmt.Errorf("there is no %s", pattern)
		}
		for _, name := range names {
			b, err := os.ReadFile(name)
			if err != nil {
				return s, err
			}
			in = append(in, project.Input{Name: filepath.Base(name), Data: b})
		}
	}
	if s.Manifest, err = project.ReadManifest(in[0]); err == nil {
		s.Project, err = project.Read(in[1:]...)
	}
	return s, err
}

// Compare reads the data block with the generated code, and compares every value in it.
func (b Block) Compare(ctx context.Context, t testing.TB, c *client.Client) {
	t.Helper()
	got, err := b.read(ctx, c)
	if err != nil {
		t.Errorf("%s: %v", b.Block.Name, err)
		return
	}
	for _, l := range b.leaves {
		v, err := at(reflect.ValueOf(got), strings.TrimPrefix(l.Path, b.Block.Name))
		if err != nil {
			t.Errorf("%s: %v", l.Path, err)
			continue
		}
		var want string
		if json.Unmarshal(l.Value, &want) != nil {
			want = string(l.Value) // a number or a bool
		}
		if s := text(v, l.Datatype); s != want && !sameFloat(v, want) {
			t.Errorf("%s: %s, want %s", l.Path, s, want)
		}
	}
}

var step = regexp.MustCompile(`^(?:\.([^.\[]+)|\[([-\d,]+)\])`)

// at follows a path in a generated type by the names and limits in its tags.
func at(v reflect.Value, path string) (reflect.Value, error) {
	limits := ""
	for path != "" {
		m := step.FindStringSubmatch(path)
		if m == nil {
			return v, fmt.Errorf("%q is no path", path)
		}
		path = path[len(m[0]):]
		if m[1] == "" {
			low := strings.Split(strings.TrimPrefix(limits, "Array["), ",")
			for i, n := range strings.Split(m[2], ",") {
				l, _, _ := strings.Cut(low[i], "..")
				first, err1 := strconv.Atoi(l)
				index, err2 := strconv.Atoi(n)
				if err1 != nil || err2 != nil {
					return v, fmt.Errorf("the index %s in %s", m[2], limits)
				}
				v = v.Index(index - first)
			}
			continue
		}
		i := 0
		for i < v.NumField() && v.Type().Field(i).Tag.Get("s7name") != m[1] {
			i++
		}
		if i == v.NumField() {
			return v, fmt.Errorf("no member %s", m[1])
		}
		limits, v = v.Type().Field(i).Tag.Get("s7type"), v.Field(i)
	}
	return v, nil
}

// text writes a value as s7-ground-truth does.
func text(v reflect.Value, datatype string) string {
	switch x := v.Interface().(type) {
	case time.Duration:
		if datatype == "LTIME" || datatype == "LTOD" {
			return strconv.FormatInt(x.Nanoseconds(), 10)
		}
		return strconv.FormatInt(x.Milliseconds(), 10)
	case time.Time:
		layout, ok := map[string]string{"DATE": time.DateOnly, "DATE_AND_TIME": "2006-01-02T15:04:05.000"}[datatype]
		if !ok { // DTL and LDT
			layout = "2006-01-02T15:04:05.000000000"
		}
		return x.Format(layout)
	case string:
		if strings.HasPrefix(datatype, "STRING") { // bytes in the code page of the project, here Latin-1
			var b strings.Builder
			for _, c := range []byte(x) {
				b.WriteRune(rune(c))
			}
			return b.String()
		}
	case byte:
		if datatype == "CHAR" {
			return string(rune(x))
		}
	case rune:
		if datatype == "WCHAR" {
			return string(x)
		}
	}
	return fmt.Sprint(v.Interface())
}

func sameFloat(v reflect.Value, want string) bool {
	if !v.CanFloat() {
		return false
	}
	f, err := strconv.ParseFloat(want, v.Type().Bits())
	return err == nil && f == v.Float()
}
