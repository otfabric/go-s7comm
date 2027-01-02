//go:build interop

// SPDX-License-Identifier: MIT

package harness

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/internal/testserver"
)

// server is a server of s7comm-interop, and what it is known to do and not to do.
type server struct {
	name  string // of its adapter
	image string // the variable with the name of its image
	// capabilities are the plus.* ones that it declares. There must be no other and none
	// less: each says which fixtures are asked.
	capabilities []string
	// unsupported has the fixtures that it cannot serve, with what it does not declare.
	unsupported map[string][]string
	// together: it refuses a type asked for by its id, and gives it with all others.
	together bool
	// trimmed: it sends the text of the device without the blanks that pad its fields.
	trimmed bool
}

var servers = []server{
	{
		name: "java", image: "S7PLUS_HARNESS_JAVA_IMAGE", together: true, trimmed: true,
		capabilities: []string{"plus.access-level", "plus.access-refused", "plus.areas", "plus.block-list", "plus.browse", "plus.read", "plus.session", "plus.structures"},
		unsupported:  map[string][]string{"other-blocks": {"plus.other-blocks"}, "recorded-structures": {"plus.recorded-types"}},
	},
	{
		name: "plus-python", image: "S7PLUS_HARNESS_PLUS_PYTHON_IMAGE",
		capabilities: []string{"plus.access-level", "plus.block-list", "plus.browse", "plus.other-blocks", "plus.read", "plus.recorded-types", "plus.session", "plus.type-by-number"},
		unsupported:  map[string][]string{"areas": {"plus.areas"}, "structures": {"plus.structures"}, "text-arrays": {"plus.structures"}},
	},
}

// fixtures are those of s7comm-interop for S7comm-plus. Each one is there, and there is no other.
var fixtures = []string{"access-refused", "areas", "other-blocks", "recorded-structures", "scalars", "session", "structures", "text-arrays", "type-by-number"}

// directory returns the fixtures in the checkout of s7comm-interop.
func directory(t *testing.T) string {
	t.Helper()
	root := os.Getenv("S7PLUS_HARNESS_DIR")
	if root == "" {
		testserver.Missing(t, "s7comm-interop", errors.New("S7PLUS_HARNESS_DIR is not set; make plus-harness sets it"))
	}
	dir, err := filepath.Abs(filepath.Join(root, "fixtures", "s7commplus"))
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// The tables here against the fixtures: a fixture that is new or gone, and a known
// difference in a fixture that is not asked.
func TestTables(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(directory(t), "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	var there []string
	for _, f := range files {
		there = append(there, strings.TrimSuffix(filepath.Base(f), ".json"))
	}
	if !slices.Equal(there, fixtures) {
		t.Errorf("s7comm-interop has the fixtures\n%q, and here are\n%q", there, fixtures)
	}
	for _, d := range known {
		asked := slices.ContainsFunc(servers, func(s server) bool { return s.name == d.server && s.unsupported[d.fixture] == nil })
		if !asked || !slices.Contains(fixtures, d.fixture) || d.reason == "" || len(d.at) == 0 {
			t.Errorf("the known difference of %s in %s is of nothing that is asked, or has no reason or result", d.server, d.fixture)
		}
	}
	for _, s := range servers {
		for id := range s.unsupported {
			if !slices.Contains(fixtures, id) {
				t.Errorf("%s: no fixture %s", s.name, id)
			}
		}
	}
}

// Every fixture against every server, one container after the other. What a fixture
// expects has to come, but for what the table known has, and that has to be exactly so.
func TestHarness(t *testing.T) {
	dir := directory(t)
	testserver.Need(t)
	for _, s := range servers {
		t.Run(s.name, func(t *testing.T) {
			image := os.Getenv(s.image)
			if image == "" {
				testserver.Missing(t, "image of "+s.name, errors.New(s.image+" is not set; make plus-harness sets it"))
			}
			if got := declared(t, image); !slices.Equal(got, s.capabilities) {
				t.Errorf("the server declares\n%q, and not\n%q", got, s.capabilities)
			}
			for _, id := range fixtures {
				f := load(t, filepath.Join(dir, id+".json"))
				missing := slices.DeleteFunc(f.Requires, func(c string) bool { return slices.Contains(s.capabilities, c) })
				if !slices.Equal(missing, s.unsupported[id]) {
					t.Errorf("%s needs %q, which the server does not declare, and not %q", id, missing, s.unsupported[id])
				} else if len(missing) > 0 {
					t.Logf("%s: not asked, the server does not declare %q", id, missing)
					continue
				}
				t.Run(id, func(t *testing.T) { s.run(t, image, dir, f) })
			}
		})
	}
}

// declared returns what the server in an image says that it can do.
func declared(t *testing.T, image string) (all []string) {
	t.Helper()
	out := testserver.Docker(t, "run", "--rm", "--network=none", "--cap-drop=ALL", image, "print-capabilities")
	var document struct{ Server []string }
	if err := json.Unmarshal([]byte(out[max(0, strings.Index(out, "{")):]), &document); err != nil {
		t.Fatalf("%v in %s", err, out)
	}
	for _, c := range document.Server {
		if strings.HasPrefix(c, "plus.") {
			all = append(all, c)
		}
	}
	slices.Sort(all)
	return all
}

var certificate = regexp.MustCompile(`"certificate_sha256": *"([0-9a-f]{64})"`)

// start starts the server in an image with a fixture, and returns where it is and the digest
// of its certificate.
func start(t *testing.T, image, dir, fixture string) (address string, pin [sha256.Size]byte) {
	t.Helper()
	var container testserver.Server
	container.Run(t, `"server_ready"`, "-e", "SNAP_INTEROP_PORT=1102", "-e", "SNAP_INTEROP_FIXTURE=/fixtures/"+fixture+".json", "-v", dir+":/fixtures:ro", image)
	match := certificate.FindStringSubmatch(container.Log(t))
	if match == nil {
		t.Fatal("the server does not say which certificate it has")
	}
	digest, err := hex.DecodeString(match[1])
	if err != nil {
		t.Fatal(err)
	}
	return container.Address, [sha256.Size]byte(digest)
}

func (s server) run(t *testing.T, image, dir string, f *fixture) {
	address, pin := start(t, image, dir, f.ID)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	results := ask(ctx, address, pin, f, s)
	differences := 0
	for _, r := range results {
		t.Logf("step %d, %s: %s", r.step, r.name, r.got)
	}
	for _, d := range known {
		if d.server == s.name && d.fixture == f.ID {
			differences += len(d.at)
			t.Logf("known difference: %s", d.reason)
		}
	}
	for _, problem := range judge(s.name, f.ID, results, known) {
		t.Error(problem)
	}
	t.Logf("%d results, %d of them known differences", len(results), differences)
}

// fixture is one of s7comm-interop, as far as this suite uses it.
type fixture struct {
	ID       string
	Requires []string
	Server   struct {
		Device      string
		AccessLevel uint32
		Blocks      []struct {
			Number  uint32
			Name    string
			Members []member
		}
		Tags []struct {
			Area    struct{ Type string }
			Members []member
		}
		OtherBlocks []struct {
			Object string
			Class  uint32
			Name   string
			Number uint32
		}
	}
	Expectations []json.RawMessage
	steps        []step
}

// member is what a fixture declares. An array has pairs of Bounds, and its elements in Value,
// those of the last dimension first. A member of an array of structures has Values.
type member struct {
	Name    string
	Type    string
	Length  uint16
	Bounds  []int32
	Value   json.RawMessage
	Values  []json.RawMessage
	Members []member
}

// areas has the names that module plus gives to the areas of the fixtures.
var areas = map[string]string{"markers": "bit memory", "inputs": "inputs", "outputs": "outputs"}

// step is what a fixture asks for and expects. A field that is not here is an error, so
// that nothing that a fixture expects is left out in silence.
type step struct {
	Operation string `json:"operation"`
	Outcome   string `json:"outcome"`
	Access    string `json:"access"`
	Block     uint32 `json:"block"`
	Clients   int    `json:"clients"`
	Blocks    []struct {
		Number uint32 `json:"number"`
		Name   string `json:"name"`
	} `json:"blocks"`
	Members []struct {
		Name string `json:"name"`
		Type string `json:"type"`
	} `json:"members"`
	Values []value `json:"values"`
}

type value struct {
	Name    string          `json:"name"`
	Type    string          `json:"type"`
	Value   json.RawMessage `json:"value"`
	Outcome string          `json:"outcome"`
	want    want            // Value, in the Go type that module plus has for Type, or an error
}

func load(t *testing.T, path string) *fixture {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{}
	if err := json.Unmarshal(raw, f); err != nil {
		t.Fatal(err)
	}
	if f.ID+".json" != filepath.Base(path) || len(f.Expectations) == 0 {
		t.Fatalf("%s is the fixture %q with %d steps", path, f.ID, len(f.Expectations))
	}
	// A fixture has the bare name of a tag. Module plus has the name of its area before it.
	tags := map[string]string{}
	for _, g := range f.Server.Tags {
		area := areas[g.Area.Type]
		if area == "" {
			t.Fatalf("the area %q is not known to this suite", g.Area.Type)
		}
		for _, m := range g.Members {
			if tags[m.Name] != "" {
				t.Fatalf("two tags %q: a bare name does not say which", m.Name)
			}
			tags[m.Name] = area + "." + m.Name
		}
	}
	for i, e := range f.Expectations {
		var s step
		strict := json.NewDecoder(bytes.NewReader(e))
		strict.DisallowUnknownFields()
		if err := strict.Decode(&s); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		for j, m := range s.Members {
			if tag := tags[m.Name]; tag != "" {
				s.Members[j].Name = tag
			}
		}
		for j := range s.Values {
			if tag := tags[s.Values[j].Name]; tag != "" {
				s.Values[j].Name = tag
			}
			if err := s.Values[j].decode(); err != nil {
				t.Fatalf("step %d: %s: %v", i, s.Values[j].Name, err)
			}
		}
		f.steps = append(f.steps, s)
	}
	return f
}

// goTypes has the Go type of a value of each type of the fixtures, as the README of
// module plus lists them.
var goTypes = map[string]reflect.Type{
	"BOOL": reflect.TypeFor[bool](), "BYTE": reflect.TypeFor[uint8](), "CHAR": reflect.TypeFor[uint8](),
	"WORD": reflect.TypeFor[uint16](), "INT": reflect.TypeFor[int16](), "DWORD": reflect.TypeFor[uint32](), "DINT": reflect.TypeFor[int32](),
	"REAL": reflect.TypeFor[float32](), "LREAL": reflect.TypeFor[float64](), "USINT": reflect.TypeFor[uint8](), "UINT": reflect.TypeFor[uint16](),
	"UDINT": reflect.TypeFor[uint32](), "SINT": reflect.TypeFor[int8](), "ULINT": reflect.TypeFor[uint64](), "LINT": reflect.TypeFor[int64](),
	"LWORD": reflect.TypeFor[uint64](), "STRING": reflect.TypeFor[string](), "WSTRING": reflect.TypeFor[string](),
}

func (v *value) decode() error {
	switch v.Outcome {
	case "", "success":
	case "name-unknown":
		v.want = want{is: plus.ErrName}
		return nil
	default:
		return fmt.Errorf("the outcome %q is not known to this suite", v.Outcome)
	}
	typ, raw := goTypes[v.Type], bytes.TrimSpace(v.Value)
	if typ == nil || len(raw) == 0 {
		return fmt.Errorf("the value %s of type %q", raw, v.Type)
	}
	switch v.Type {
	case "CHAR": // a text of one character, which is an octet
		var text string
		if err := json.Unmarshal(raw, &text); err != nil || len(text) != 1 {
			return fmt.Errorf("%s is no Char: %w", raw, err)
		}
		v.want = want{value: text[0]}
		return nil
	case "ULINT", "LINT", "LWORD": // numbers in a text
		raw = bytes.Trim(raw, `"`)
	}
	if raw[0] == '[' {
		typ = reflect.SliceOf(typ)
	}
	into := reflect.New(typ)
	if err := json.Unmarshal(raw, into.Interface()); err != nil {
		return err
	}
	v.want = want{value: into.Elem().Interface()}
	return nil
}
