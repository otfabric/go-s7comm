// SPDX-License-Identifier: MIT

package wire

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

// subscriptionRecordings has the octets in testdata/s7commplus-python/subscriptions.json by
// their name. Its README says where they are from.
func subscriptionRecordings(t *testing.T) map[string][]byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/s7commplus-python/subscriptions.json")
	if err != nil {
		t.Fatal(err)
	}
	var all []struct{ Name, Hex string }
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	named := map[string][]byte{}
	for _, r := range all {
		named[r.Name] = unhex(t, r.Hex)
	}
	if len(named) != 6 {
		t.Fatalf("%d recordings", len(named))
	}
	return named
}

// The request of S7CommPlusDriver to a CPU, but for the limit of the credit: this package
// sets none, as TIA Portal does in the other recorded request.
func TestCreateSubscriptionRecordings(t *testing.T) {
	recorded := subscriptionRecordings(t)
	driver, portal := recorded["create, S7CommPlusDriver"], recorded["create, TIA Portal"]
	got := CreateSubscription(7, 0x3B3, 2, Subscription{Container: 0x70000CB8, Number: 0, Counter: 1, Cycle: 100},
		Address{Block: 0x8A0E0027, Path: []uint32{0x25, 0x1A}})
	h := got[:requestHeaderSize]
	if !bytes.Equal(h, unhex(t, "31 0000 04ca 0000 0007 000003b3 34")) {
		t.Errorf("header %x", h)
	}
	credit := unhex(t, "a3 881d 0007 000a")
	if bytes.Count(driver, credit) != 1 {
		t.Fatal("another credit in the recording")
	}
	want := bytes.Replace(driver, credit, unhex(t, "a3 881d 0007 ffff"), 1)
	if got = got[requestHeaderSize:]; !bytes.Equal(got, want) {
		t.Errorf("the request:\n got %x\nwant %x", got, want)
	}

	// That of TIA Portal is for its own diagnosis: another kind, no addresses, another
	// route mode, and no credit limit. What is around them is the same.
	m, err := readAll(portal)
	if err != nil {
		t.Fatal(err)
	}
	got = CreateSubscription(0x8F, 0x7000103D, 0x12, Subscription{Container: 0x7000103E, Number: 0x56 - 1, Counter: 1, Cycle: 900})
	for _, change := range [][2]string{{"a3 883a 0002 00", "a3 883a 0002 03"}, {"a3 8810 0002 14", "a3 8810 0002 01"}} {
		from := unhex(t, change[0])
		if bytes.Count(got, from) != 1 {
			t.Fatalf("%x in %x", from, got)
		}
		got = bytes.Replace(got, from, unhex(t, change[1]), 1)
	}
	if !bytes.Equal(got, m.Data) {
		t.Errorf("the request:\n got %x\nwant %x", got, m.Data)
	}
}

// A tag has the sub-area of the areas in its reference, and all else is the same.
func TestCreateSubscriptionTag(t *testing.T) {
	at := func(block uint32) []byte {
		return CreateSubscription(1, 2, 3, Subscription{Container: 4, Counter: 1, Cycle: 100}, Address{Block: block, Path: []uint32{9, 1}})
	}
	reference := func(block uint32, subArea uint32) []byte {
		b := append(appendVLQ(appendVLQ(nil, 0x80040003), 1), 0)
		return appendVLQ(append(appendVLQ(b, block), 0), subArea)
	}
	for block := uint32(firstArea); block <= lastArea; block++ {
		if got := at(block); !bytes.Contains(got, reference(block, 3736)) {
			t.Errorf("area %d: %x", block, got)
		}
	}
	for _, block := range []uint32{0x8A0E0001, firstArea - 1, lastArea + 1} {
		if got := at(block); !bytes.Contains(got, reference(block, 2550)) {
			t.Errorf("block %#x: %x", block, got)
		}
	}
}

func TestDeleteSubscriptionRecording(t *testing.T) {
	want := subscriptionRecordings(t)["delete, S7CommPlusDriver"]
	got := DeleteSubscription(9, 0x3B3, 0x70000CB8, 3)
	if !bytes.Equal(got[:requestHeaderSize], unhex(t, "31 0000 04d4 0000 0009 000003b3 34")) || !bytes.Equal(got[requestHeaderSize:], want) {
		t.Errorf("%x, want %x", got, want)
	}
}

// The sizes that package plus counts with are those of the request, and never too small.
func TestSubscribedSize(t *testing.T) {
	most := Subscription{Container: 1<<32 - 1, Number: 1<<32 - 1, Counter: 255, Cycle: 1<<32 - 1}
	var addresses []Address
	size := 0
	for i := range 300 {
		a := Address{Block: 0x8A0E0000 + uint32(i), Path: make([]uint32, i%7)}
		for k := range a.Path {
			a.Path[k] = 1 << (5 * k)
		}
		addresses = append(addresses, a)
		size += SubscribedSize(a, uint32(i+1))
		if n := len(CreateSubscription(1, 2, 1<<32-1, most, addresses...)); n > size+SubscriptionOverhead || n < size+SubscriptionOverhead-10 {
			t.Fatalf("%d addresses: %d octets, and %d were counted", i+1, n, size+SubscriptionOverhead)
		}
	}
}

// The number of the object begins again before it would have 32 bits.
func TestSubscriptionNumbers(t *testing.T) {
	for number, want := range map[uint32]string{0: "7fffc001", 1: "7fffc002", maxRelations - 1: "7fffffff", maxRelations: "7fffc001", 1<<32 - 1: "7fffc010"} {
		b := CreateSubscription(1, 2, 3, Subscription{Number: number})
		relation := unhex(t, want)
		name := fmt.Sprintf("Subscription_%d", binary.BigEndian.Uint32(relation))
		if !bytes.Contains(b, append([]byte{elemObject}, relation...)) || !bytes.Contains(b, []byte(name)) {
			t.Errorf("%d: %x", number, b)
		}
	}
}

func TestDecodeCreated(t *testing.T) {
	for name, tt := range map[string]struct {
		payload string
		value   ReturnValue
		id      uint32
		problem string
	}{
		"created":                    {"00 01 8780c0a040 05 00000000", 0, 0x70101040, ""},
		"created, more than one id":  {"00 02 8733 8734 05 00000000", 0, 0x3B3, ""},
		"created with a warning":     {"a0a08080808080 8011 01 8733", 0x4080000000000011, 0x3B3, ""},
		"refused":                    {"d180b3a08086b9ff89 00 05 00000000", 0xA2019A00019CFF89, 0, ""},
		"refused and created":        {"d180b3a08086b9ff89 01 8733", 0xA2019A00019CFF89, 0x3B3, ""},
		"refused, nothing behind it": {"d180b3a08086b9ff89", 0xA2019A00019CFF89, 0, ""},
		"refused, and a number":      {"d180b3a08086b9ff89 8734 00000000", 0xA2019A00019CFF89, 0, ""},
		"refused, and two ids":       {"d180b3a08086b9ff89 02 8733 8734", 0xA2019A00019CFF89, 0, ""},
		"refused, half an id":        {"d180b3a08086b9ff89 01 87", 0xA2019A00019CFF89, 0, ""},
		"no id":                      {"00 00", 0, 0, "no id of the new subscription"},
		"the id 0":                   {"00 01 00", 0, 0, "no id of the new subscription"},
		"half an id":                 {"00 01 87", 0, 0, "malformed"},
		"nothing behind it":          {"00", 0, 0, "malformed"},
		"empty":                      {"", 0, 0, "malformed"},
	} {
		value, id, err := DecodeCreated(unhex(t, tt.payload))
		if value != tt.value || id != tt.id || (err == nil) != (tt.problem == "") || err != nil && !strings.Contains(err.Error(), tt.problem) {
			t.Errorf("%s: %v, 0x%X, %v", name, value, id, err)
		}
	}
}

// The object for the subscriptions is the second id in the reply that opens the session.
func TestDecodeSessionReplyContainer(t *testing.T) {
	for ids, want := range map[string]uint32{"02 8735 8728": 0x3A8, "03 8735 8728 8733": 0x3A8, "01 8735": 0} { // the first is recorded
		r, err := DecodeSessionReply(unhex(t, "00"+ids+replyObj+"a3 8232 0004 05"+replyEnd))
		if err != nil || r.Session != 0x3B5 || r.Container != want {
			t.Errorf("%s: %+v, %v", ids, r, err)
		}
	}
}

func notificationText(m Notification) string {
	s := fmt.Sprintf("tick %d, number %d, time %d, counter %d:", m.Tick, m.Sequence, m.Time, m.Counter)
	for _, i := range m.Items {
		if i.Refused != 0 {
			s += fmt.Sprintf(" %d!%02x", i.Number, i.Refused)
			continue
		}
		v := i.Value
		s += fmt.Sprintf(" %d=%02x:%s", i.Number, v.Type, valueText(scalar{typ: v.Type, raw: v.Raw, num: v.Num}))
		if v.Array {
			s += fmt.Sprintf("[%d]", v.Count)
		}
	}
	return s
}

// The recorded notifications. Two have structures, which no variable of this package is:
// what is in front of the first one is compared.
func TestDecodeNotificationRecordings(t *testing.T) {
	recorded := subscriptionRecordings(t)
	r, err := DecodeResponse(recorded["notification, watch table of TIA Portal"])
	if err != nil || !r.Notification || r.Subscription != 0x70400025 {
		t.Fatalf("%+v, %v", r, err)
	}
	m, err := DecodeNotification(r.Payload, 9)
	want := "tick 0, number 5, time 0, counter 1: 7=14:01000006278ab08c18c456364dfc0dd0800000000f000000 8=02:00 9=01:00"
	if got := notificationText(m); err != nil || got != want {
		t.Errorf("%s, %v; want\n%s", got, err, want)
	}

	for name, tt := range map[string]struct {
		id                uint32
		sequence, records int // where the records begin
		time              uint64
		before            string // the records in front of the structure
	}{
		"notification, state of the CPU": {0x7000103F, 2, 17, 0x00065B8BA19931A9, ""},
		"notification, events":           {0x70001040, 531, 18, 0x00065B8BBDD2A0CE, "13=04:00000000 14=04:00000000 15=08:00000004"},
	} {
		message, err := readAll(recorded[name])
		if err != nil {
			t.Fatal(err)
		}
		r, err := DecodeResponse(message.Data)
		if err != nil || r.Subscription != tt.id {
			t.Errorf("%s: 0x%X, %v", name, r.Subscription, err)
		}
		if _, err := DecodeNotification(r.Payload, 16); !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "value of type 0x17") {
			t.Errorf("%s: %v", name, err)
		}
		// The same with an end in front of the structure.
		head := tt.records
		for range strings.Fields(tt.before) {
			head += 1 + 4 + 2 + 1
		}
		m, err := DecodeNotification(append(bytes.Clone(r.Payload[:head]), 0), 16)
		want := strings.TrimSuffix(fmt.Sprintf("tick 0, number %d, time %d, counter 2: %s", tt.sequence, tt.time, tt.before), " ")
		if got := notificationText(m); err != nil || got != want {
			t.Errorf("%s: %s, %v; want %s", name, got, err, want)
		}
	}
}

func TestDecodeNotification(t *testing.T) {
	const head = "0400 0000 0000 00 05 01"
	for name, tt := range map[string]struct {
		payload string
		want    string // or the error
	}{
		"empty":                       {head + "00 00000000", "tick 0, number 5, time 0, counter 1:"},
		"empty, and nothing behind":   {head + "00", "tick 0, number 5, time 0, counter 1:"},
		"with a tick":                 {"0400 0000 0000 ff 8813 ff 00", "tick 255, number 1043, time 0, counter 255:"},
		"with a time":                 {"0400 0000 0000 00 05 00 01020304050607 09 00", "tick 0, number 5, time 283686952306183, counter 9:"},
		"with a time of 0":            {"0400 0000 0000 00 05 00 00000000000000 09 00", "tick 0, number 5, time 0, counter 9:"},
		"values":                      {head + "92 00000002 0007 fffe 9b 01 0008 7f 00", "tick 0, number 5, time 0, counter 1: 2=07:fffe 1=08:ffffffff"},
		"an array":                    {head + "92 00000001 1007 02 0001 0002 00", "tick 0, number 5, time 0, counter 1: 1=07:00010002[2]"},
		"errors":                      {head + "13 00000003 03 00000001 00", "tick 0, number 5, time 0, counter 1: 3!13 1!03"},
		"an object behind it":         {head + "00 a1 00000000", "tick 0, number 5, time 0, counter 1:"},
		"a value twice":               {head + "92 00000002 0007 fffe 9b 02 0007 0001 00", "item 2 twice"},
		"a value and an error":        {head + "92 00000002 0007 fffe 13 00000002 00", "item 2 twice"},
		"item 0":                      {head + "92 00000000 0007 fffe 00", "item 0, and only 3 were asked for"},
		"an item too many":            {head + "92 00000004 0007 fffe 00", "item 4, and only 3 were asked for"},
		"an error of an item of none": {head + "13 ffffffff 00", "item 4294967295, and only 3"},
		"another record":              {head + "9c 00000001 00", "record 0x9C"},
		"an alarm":                    {head + "83 0001 00", "record 0x83"},
		"no end":                      {head + "92 00000002 0007 fffe", "malformed"},
		"a count that is too large":   {head + "92 00000002 100a 8fffffff7f 00", "malformed"},
		"a text that is too long":     {head + "92 00000002 0015 8fffffff7f 00", "malformed"},
		"half a time":                 {"0400 0000 0000 00 05 00 010203", "malformed"},
		"half a head":                 {"0400 0000 0000 00", "malformed"},
		"nothing":                     {"", "malformed"},
	} {
		m, err := DecodeNotification(unhex(t, tt.payload), 3)
		got := notificationText(m)
		if err != nil {
			if got = err.Error(); m.Items != nil {
				t.Errorf("%s: items beside an error", name)
			}
		}
		if got != tt.want && (err == nil || !strings.Contains(got, tt.want)) {
			t.Errorf("%s: %s; want %s", name, got, tt.want)
		}
	}
}

// A notification costs no more than what can be in it: a hostile count is refused before
// anything is allocated for it, and a number that comes again ends it.
func TestDecodeNotificationCost(t *testing.T) {
	flood := unhex(t, "0400 0000 0000 00 05 01")
	for i := range 20000 {
		flood = append(flood, unhex(t, fmt.Sprintf("9b %02x 0002 01", i%40+1))...)
	}
	count := unhex(t, "0400 0000 0000 00 05 01 92 00000001 100a 8fffffff7f")
	for name, payload := range map[string][]byte{"a flood of values": flood, "a hostile count": count} {
		if n := testing.AllocsPerRun(20, func() {
			if _, err := DecodeNotification(payload, 40); err == nil {
				t.Error("no error")
			}
		}); n > 25 {
			t.Errorf("%s: %.0f allocations", name, n)
		}
	}
}

func FuzzDecodeNotification(f *testing.F) {
	for _, s := range []string{"040000000000 00 05 01 92 00000002 0007 fffe 9b 01 0008 7f 13 00000003 00 00000000",
		"040000000000 00 05 00 01020304050607 09 00 00000000", "040000000000 00 05 01 92 00000001 1007 02 0001 0002 00"} {
		b, _ := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
		f.Add(b, 3)
	}
	f.Fuzz(func(t *testing.T, payload []byte, n int) {
		n = max(0, min(n, 50))
		m, err := DecodeNotification(payload, n)
		if err != nil {
			if !errors.Is(err, ErrMalformed) && !errors.Is(err, ErrUnsupported) {
				t.Errorf("an error of no kind: %v", err)
			}
			return
		}
		if len(m.Items) > n || m.Time>>56 != 0 {
			t.Errorf("%+v", m)
		}
		seen := map[int]bool{}
		for _, i := range m.Items {
			if i.Number < 1 || i.Number > n || seen[i.Number] || len(i.Value.Raw) > len(payload) {
				t.Errorf("%+v", i)
			}
			seen[i.Number] = true
		}
	})
}

// The cases of s7commplus-lean, which are made up: that two decoders agree.
func TestCorpusNotifications(t *testing.T) {
	cases := loadCases(t, "testdata/s7commplus-lean/notification.json")["notification"]
	if len(cases) != 235 {
		t.Fatalf("%d cases", len(cases))
	}
	// Refused here, by design: a number of an item that nobody asked for, or that comes
	// twice, and values of forms that no variable of this module has.
	stricter := map[string]int{"item ": 0, "array of type 0x14": 0, "value with flags 0x40": 0}
next:
	for _, c := range cases {
		in := unhex(t, c.Input)
		r, err := DecodeResponse(in)
		if err == nil && !r.Notification {
			err = errors.New("no notification")
		}
		var m Notification
		if err == nil {
			m, err = DecodeNotification(r.Payload, 1<<31-1)
		}
		if (err == nil) != (c.Expected.Status == "accept") {
			for why := range stricter {
				if err != nil && strings.Contains(err.Error(), why) {
					stricter[why]++
					continue next
				}
			}
			t.Errorf("%s %s: %v, and the corpus says %s", c.ID, c.Input, err, c.Expected.Status)
			continue
		}
		if err != nil {
			continue
		}
		when := "-"
		if in[len(in)-len(r.Payload)+7+variableLength(m.Sequence)] == 0 {
			when = fmt.Sprint(m.Time)
		}
		slices.SortFunc(m.Items, func(a, b Notified) int { return a.Number - b.Number }) // the corpus has them so
		var values, refused []string
		for _, i := range m.Items {
			if i.Refused != 0 {
				refused = append(refused, fmt.Sprintf("%d=%d", i.Number, i.Refused))
			} else {
				values = append(values, fmt.Sprintf("%d=%s", i.Number, valueText(scalar{typ: i.Value.Type, raw: i.Value.Raw, num: i.Value.Num})))
			}
		}
		got := fmt.Sprintf("%d:%d:%d:%s:%d:%s:%s", r.Subscription, m.Tick, m.Sequence, when, m.Counter, strings.Join(values, ","), strings.Join(refused, ","))
		if got != c.Expected.Result {
			t.Errorf("%s %s:\n got %s\nwant %s", c.ID, c.Input, got, c.Expected.Result)
		}
	}
	if want := map[string]int{"item ": 1, "array of type 0x14": 10, "value with flags 0x40": 12}; !maps.Equal(stricter, want) {
		t.Errorf("refused here only: %v, want %v", stricter, want)
	}
}

func variableLength(n uint32) int { return len(appendVLQ(nil, n)) }
