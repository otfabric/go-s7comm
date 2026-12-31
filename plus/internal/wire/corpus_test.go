// SPDX-License-Identifier: MIT

package wire

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type corpusCase struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Input    string `json:"input_hex"`
	Expected struct {
		Status   string `json:"status"`
		Result   string `json:"result"`
		Consumed int    `json:"consumed"`
	} `json:"expected"`
}

func loadCorpus(t testing.TB) map[string][]corpusCase {
	t.Helper()
	raw, err := os.ReadFile("testdata/s7commplus-lean/decode.json")
	if err != nil {
		t.Fatal(err)
	}
	var all []corpusCase
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	kinds := map[string][]corpusCase{}
	for _, c := range all {
		kinds[c.Kind] = append(kinds[c.Kind], c)
	}
	return kinds
}

func unhex(t testing.TB, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// valueText is a value as the corpus writes it: the octets, with numbers of
// variable length widened to the size of their type.
func valueText(s scalar) string {
	switch s.typ {
	case typeUDInt, typeAID, typeDInt:
		return hex.EncodeToString(binary.BigEndian.AppendUint32(nil, uint32(s.num)))
	case typeULInt, typeLInt, typeTimespan:
		return hex.EncodeToString(binary.BigEndian.AppendUint64(nil, s.num))
	}
	return hex.EncodeToString(s.raw)
}

// readAll reads the one message that data must be, without its system events.
func readAll(data []byte) (Message, error) {
	r := NewReader(bytes.NewReader(data), 1<<20)
	for {
		m, err := r.Next()
		if err != nil {
			return m, err
		}
		if m.Version == VersionEvent {
			e, err := DecodeEvent(m.Data)
			if err != nil {
				return m, err
			}
			if e.Fatal {
				return m, errors.New("fatal event")
			}
			continue
		}
		if _, err := r.Next(); !errors.Is(err, io.EOF) {
			return m, fmt.Errorf("after the message: %v", err)
		}
		return m, nil
	}
}

// sortIncoming says what a client that waits for the reply with number want
// does with the first frame of a message. As in the corpus, the frame may end
// early and needs no trailer.
func sortIncoming(input []byte) (string, error) {
	if len(input) < 6 || input[2] != protocolID {
		return "", errors.New("no frame")
	}
	want, version := binary.BigEndian.Uint16(input), input[3]
	n := int(binary.BigEndian.Uint16(input[4:]))
	data := input[6:min(6+n, len(input))]
	if version == VersionEvent {
		e, err := DecodeEvent(data)
		if err == nil && e.Fatal {
			err = errors.New("fatal event")
		}
		return "skip", err
	}
	if version == versionProtected {
		return "", ErrProtectedFrame
	}
	r, err := DecodeResponse(data)
	switch {
	case err != nil && len(data) < responseHeaderSize:
		return "", errShortHeader
	case err != nil:
		return "", err
	case r.Notification:
		return "note:" + hex.EncodeToString(data), nil
	case want-r.Sequence-1 < 0x7FFF: // 1 to 0x7FFF behind
		return "stale", nil // a later number is a reply too, to be refused by whoever waits
	}
	return "reply", nil
}

func decodeCase(kind string, in []byte) (result string, consumed int, err error) {
	c := cursor{b: in}
	switch kind {
	case "u32":
		result = strconv.FormatUint(uint64(c.vu32()), 10)
	case "u64":
		result = strconv.FormatUint(c.vu64(), 10)
	case "i32":
		result = strconv.FormatInt(int64(c.vi32()), 10)
	case "i64":
		result = strconv.FormatInt(c.vi64(), 10)
	case "pvalue":
		result = valueText(c.scalar())
	case "createobj":
		var r SessionReply
		if r, err = DecodeSessionReply(in); err == nil && r.Return.Failed() {
			err = errors.New("refused")
		}
		return hex.EncodeToString(r.Version), 0, err
	case "reassemble":
		m, err := readAll(in)
		return fmt.Sprintf("%d:%x", m.Version, m.Data), 0, err
	case "incoming":
		result, err = sortIncoming(in)
		return result, 0, err
	case "vartypes":
		e := explored{tree: tree{c: &c}}
		var p []string
		for _, m := range e.memberList() {
			p = append(p, fmt.Sprintf("%d:%d:%d:%d", m.ID, m.Type, m.Flags, m.BitFlags))
		}
		result = strings.Join(p, ";")
	case "varnames":
		e := explored{tree: tree{c: &c}}
		var p []string
		for _, name := range e.nameList() {
			p = append(p, hex.EncodeToString([]byte(name)))
		}
		result = strings.Join(p, ",")
	case "typeobject":
		result, err = decodeType(in)
		return result, 0, err
	case "readreply":
		result, err = decodeReply(in)
		return result, 0, err
	}
	return result, c.off, c.err
}

// decodeType reads the id of a type and the reply to an Explore of it. It gives
// the types of the members, each once, and how many members and names there are.
func decodeType(in []byte) (string, error) {
	c := cursor{b: in}
	id := c.u32()
	if value, err := DecodeReturnValue(in[c.off:]); err != nil || value != 0 {
		return "", fmt.Errorf("return value %v, %v", value, err)
	}
	objects, err := DecodeExplore(in[c.off:])
	if err != nil {
		for n := range 6 { // the same objects with the right end
			whole := append(bytes.Clone(in[c.off:max(c.off, len(in)-n)]), 0, 0, 0, 0)
			if _, again := DecodeExplore(whole); again == nil {
				err = errEnd
			}
		}
		return "", err
	}
	for _, o := range objects {
		if o.ID != id {
			continue
		}
		var types []string
		for _, m := range o.Members {
			if s := strconv.FormatUint(uint64(m.Struct), 10); m.Struct != 0 && !slices.Contains(types, s) {
				types = append(types, s)
			}
		}
		return fmt.Sprintf("%s;%d;%d", strings.Join(types, ","), len(o.Members), len(o.Names)), nil
	}
	return "", errors.New("no such type")
}

// decodeReply reads the number of the items and the reply to a request for
// them. The corpus does not look at what follows the two lists, so neither does
// this; where DecodeValues accepts it, it has to say the same.
func decodeReply(in []byte) (string, error) {
	if len(in) == 0 {
		return "", errors.New("no number of items")
	}
	c := cursor{b: in[1:]}
	value := c.vu64()
	items := c.items(int(in[0]))
	if c.err != nil {
		if value != 0 && strings.Contains(c.err.Error(), "were asked for") {
			return "", errOtherItem
		}
		return "", c.err
	}
	if whole, err := DecodeValues(append(bytes.Clone(in[1:1+c.off]), 5, 0, 0, 0, 0), int(in[0])); err != nil || !reflect.DeepEqual(whole, items) {
		return "", fmt.Errorf("DecodeValues: %+v, %v", whole, err)
	}
	var all []string
	refused, missing := false, false
	for _, i := range items {
		switch v := i.Value; {
		case i.Refused != 0:
			refused = true
			all = append(all, "-")
		case !i.Answered:
			missing = true
		default:
			all = append(all, "v"+valueText(scalar{typ: v.Type, raw: v.Raw, num: v.Num}))
		}
	}
	if value != 0 && !refused {
		return "refused", nil
	}
	if missing {
		return "", errors.New("no answer for an item") // which is an error of that one in package plus
	}
	return strings.Join(all, ","), nil
}

var (
	// errShortHeader is what the corpus leaves to the step after it.
	errShortHeader = errors.New("the header ends early")
	// errEnd marks a reply that differs from a good one behind its objects only.
	errEnd = errors.New("other octets than zeros after the objects")
	// errOtherItem marks a reply with an item that was not asked for, which the
	// corpus takes for a refusal of all because of its return value.
	errOtherItem = errors.New("another item")
)

// stricter reports whether err is one of the things that this package
// refuses, by design, where the corpus goes on.
func stricter(err error) bool {
	return errors.Is(err, ErrProtectedFrame) || errors.Is(err, errShortHeader) || errors.Is(err, errEnd) || errors.Is(err, errOtherItem)
}

// wantText is the answer of a case without what this package does not keep:
// the checksums of the members, and the time at which a type was changed.
func wantText(c corpusCase) string {
	want := c.Expected.Result
	switch c.Kind {
	case "vartypes":
		members := strings.Split(want, ";")
		for i, m := range members {
			if p := strings.Split(m, ":"); len(p) == 5 {
				members[i] = strings.Join(slices.Delete(p, 1, 2), ":")
			}
		}
		return strings.Join(members, ";")
	case "typeobject":
		return want[:strings.LastIndex(want, ";")]
	}
	return want
}

// wantVersion is the session version of a case as SetupSession sends it back.
func wantVersion(t *testing.T, c corpusCase) string {
	r, err := DecodeSessionReply(unhex(t, c.Input))
	if err != nil {
		t.Fatal(err)
	}
	version, _, _ := strings.Cut(c.Expected.Result, "/")
	text := fmt.Sprintf("823f0015%02x%x", len(r.Device), r.Device)
	if r.Device == "" || strings.Count(version, text) != 1 {
		t.Fatalf("%s: device %q is not in the session version", c.ID, r.Device)
	}
	return strings.Replace(version, text, "823f001500", 1)
}

func TestCorpus(t *testing.T) {
	counts := map[string]int{"u32": 281, "u64": 289, "i32": 238, "i64": 241, "pvalue": 560, "createobj": 98, "reassemble": 263, "incoming": 316,
		"vartypes": 168, "varnames": 98, "typeobject": 593, "readreply": 196}
	// What is refused here and accepted there, by design.
	strict := map[string]int{"reassemble": 11, "incoming": 94, "typeobject": 18, "readreply": 4}
	corpus := loadCorpus(t)
	for kind, n := range counts {
		t.Run(kind, func(t *testing.T) {
			if len(corpus[kind]) != n {
				t.Fatalf("%d cases, want %d", len(corpus[kind]), n)
			}
			refused := 0
			for _, c := range corpus[kind] {
				got, consumed, err := decodeCase(kind, unhex(t, c.Input))
				if c.Expected.Status == "accept" && stricter(err) {
					refused++
					continue
				}
				if (err == nil) != (c.Expected.Status == "accept") {
					t.Errorf("%s %s: error %v, corpus says %s", c.ID, c.Input, err, c.Expected.Status)
					continue
				}
				if err != nil {
					continue
				}
				want := wantText(c)
				if kind == "createobj" {
					want = wantVersion(t, c)
				}
				if got != want || consumed != c.Expected.Consumed {
					t.Errorf("%s %s: %s after %d octets, corpus has %s after %d", c.ID, c.Input, got, consumed, want, c.Expected.Consumed)
				}
			}
			if refused != strict[kind] {
				t.Errorf("%d cases are refused here only, want %d", refused, strict[kind])
			}
		})
	}
}
