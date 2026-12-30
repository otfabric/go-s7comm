// SPDX-License-Identifier: MIT

package codec

import (
	"encoding/binary"
	"math"
	"time"
)

// The date and time types of a PLC hold a wall clock without a time zone. The
// Parse functions return it as a time.Time in UTC, and the Encode functions
// write the date and the clock that their time.Time shows in its own location,
// without converting it. Which zone a PLC means is for the application to know.

const day = 24 * time.Hour

var (
	dateEpoch = time.Date(1990, 1, 1, 0, 0, 0, 0, time.UTC)
	dtLast    = time.Date(2089, 12, 31, 23, 59, 59, 999e6, time.UTC)
	ldtEpoch  = time.Unix(0, 0).UTC()
	ldtLast   = time.Unix(0, math.MaxInt64).UTC()
)

// wallClock returns the date and the clock of t as if they were UTC.
func wallClock(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
}

// civil returns a date and clock that exist: no month 13, 30 February or hour 24.
func civil(year, month, dayOfMonth, hour, minute, second, nano int) (time.Time, bool) {
	t := time.Date(year, time.Month(month), dayOfMonth, hour, minute, second, nano, time.UTC)
	ok := t.Year() == year && int(t.Month()) == month && t.Day() == dayOfMonth &&
		t.Hour() == hour && t.Minute() == minute && t.Second() == second && t.Nanosecond() == nano
	return t, ok
}

// fromBCD decodes two BCD digits.
func fromBCD(b byte) (int, bool) {
	hi, lo := int(b>>4), int(b&0x0F)
	return 10*hi + lo, hi <= 9 && lo <= 9
}

// toBCD encodes 0 to 99.
func toBCD(v int) byte { return byte(v/10<<4 | v%10) }

// weekday counts from Sunday = 1.
func weekday(t time.Time) byte { return byte(t.Weekday()) + 1 }

// ParseS5Time decodes a S5TIME: a time base of 10 ms, 100 ms, 1 s or 10 s in
// the first digit and three BCD digits.
func ParseS5Time(data []byte) (time.Duration, error) {
	v, err := parse16("S5TIME", data)
	if err != nil {
		return 0, err
	}
	hi, ok1 := fromBCD(byte(v >> 8 & 0x0F))
	lo, ok2 := fromBCD(byte(v & 0xFF))
	if v>>12 > 3 || !ok1 || !ok2 {
		return 0, outOfRange("S5TIME", "16#%04X", v)
	}
	base := 10 * time.Millisecond
	for range v >> 12 {
		base *= 10
	}
	return time.Duration(100*hi+lo) * base, nil
}

// EncodeS5Time encodes a S5TIME, 0 to 2h46m30s, with the smallest time base
// that holds val. It refuses a val that would have to be rounded: up to 9.99 s
// the steps are 10 ms, up to 99.9 s 100 ms, up to 999 s 1 s, and then 10 s.
func EncodeS5Time(val time.Duration) ([]byte, error) {
	base := 10 * time.Millisecond
	for w := range uint16(4) {
		if n := val / base; val >= 0 && n <= 999 && val%base == 0 {
			return EncodeWord(w<<12 | uint16(n/100)<<8 | uint16(toBCD(int(n%100)))), nil
		}
		base *= 10
	}
	return nil, outOfRange("S5TIME", "%v", val)
}

// ParseTime decodes a TIME: signed milliseconds.
func ParseTime(data []byte) (time.Duration, error) {
	v, err := parse32("TIME", data)
	return time.Duration(int32(v)) * time.Millisecond, err
}

// EncodeTime encodes a TIME. It refuses a val outside 32 bits of milliseconds,
// about 24.8 days, and one that is not a whole number of milliseconds.
func EncodeTime(val time.Duration) ([]byte, error) {
	ms := val / time.Millisecond
	if val%time.Millisecond != 0 || ms < math.MinInt32 || ms > math.MaxInt32 {
		return nil, outOfRange("TIME", "%v", val)
	}
	return EncodeDInt(int32(ms)), nil
}

// ParseLTime decodes a LTIME: signed nanoseconds (S7-1500).
func ParseLTime(data []byte) (time.Duration, error) {
	v, err := parse64("LTIME", data)
	return time.Duration(v), err
}

// EncodeLTime encodes a LTIME (S7-1500).
func EncodeLTime(val time.Duration) []byte { return EncodeLInt(int64(val)) }

// ParseDate decodes a DATE, 1990-01-01 to 2169-06-06, to midnight UTC.
func ParseDate(data []byte) (time.Time, error) {
	v, err := parse16("DATE", data)
	if err != nil {
		return time.Time{}, err
	}
	return dateEpoch.AddDate(0, 0, int(v)), nil
}

// EncodeDate encodes the date of val as a DATE, 1990-01-01 to 2169-06-06. The
// clock of val is not part of the type and is left out.
func EncodeDate(val time.Time) ([]byte, error) {
	d := time.Date(val.Year(), val.Month(), val.Day(), 0, 0, 0, 0, time.UTC)
	if d.Before(dateEpoch) || d.After(dateEpoch.AddDate(0, 0, math.MaxUint16)) {
		return nil, outOfRange("DATE", "%s", d.Format(time.DateOnly))
	}
	return EncodeWord(uint16(d.Sub(dateEpoch) / day)), nil
}

// ParseTimeOfDay decodes a TIME_OF_DAY: the time since midnight, in
// milliseconds, less than 24 hours.
func ParseTimeOfDay(data []byte) (time.Duration, error) {
	v, err := parse32("TIME_OF_DAY", data)
	if err != nil {
		return 0, err
	}
	d := time.Duration(v) * time.Millisecond
	if d >= day {
		return 0, outOfRange("TIME_OF_DAY", "%d ms", v)
	}
	return d, nil
}

// EncodeTimeOfDay encodes the time since midnight as a TIME_OF_DAY. It refuses
// a val outside the day and one that is not a whole number of milliseconds.
func EncodeTimeOfDay(val time.Duration) ([]byte, error) {
	if val < 0 || val >= day || val%time.Millisecond != 0 {
		return nil, outOfRange("TIME_OF_DAY", "%v", val)
	}
	return EncodeDWord(uint32(val / time.Millisecond)), nil
}

// ParseLTimeOfDay decodes a LTIME_OF_DAY: the time since midnight, in
// nanoseconds, less than 24 hours (S7-1500).
func ParseLTimeOfDay(data []byte) (time.Duration, error) {
	v, err := parse64("LTIME_OF_DAY", data)
	if err != nil {
		return 0, err
	}
	if v >= uint64(day) {
		return 0, outOfRange("LTIME_OF_DAY", "%d ns", v)
	}
	return time.Duration(v), nil
}

// EncodeLTimeOfDay encodes the time since midnight as a LTIME_OF_DAY (S7-1500).
// It refuses a val outside the day.
func EncodeLTimeOfDay(val time.Duration) ([]byte, error) {
	if val < 0 || val >= day {
		return nil, outOfRange("LTIME_OF_DAY", "%v", val)
	}
	return EncodeLTime(val), nil
}

// ParseDateAndTime decodes a DATE_AND_TIME: BCD digits, 1990 to 2089, to the
// millisecond, as a time in UTC. The weekday in the last digit follows from the
// date and is not checked.
func ParseDateAndTime(data []byte) (time.Time, error) {
	if err := wantLen("DATE_AND_TIME", data, 8); err != nil {
		return time.Time{}, err
	}
	var f [7]int
	valid := true
	for i := range f {
		v, ok := fromBCD(data[i])
		f[i], valid = v, valid && ok
	}
	ms, ok := fromBCD(data[7] >> 4)
	year := 1900 + f[0]
	if f[0] < 90 {
		year += 100
	}
	t, exists := civil(year, f[1], f[2], f[3], f[4], f[5], (10*f[6]+ms)*int(time.Millisecond))
	if !valid || !ok || !exists {
		return time.Time{}, outOfRange("DATE_AND_TIME", "16#% X", data)
	}
	return t, nil
}

// EncodeDateAndTime encodes the date and clock of val as a DATE_AND_TIME, with
// its weekday. It refuses a year outside 1990 to 2089 and a val that is not a
// whole number of milliseconds; val.Truncate(time.Millisecond) makes it one.
func EncodeDateAndTime(val time.Time) ([]byte, error) {
	t := wallClock(val)
	ms := t.Nanosecond() / int(time.Millisecond)
	if t.Before(dateEpoch) || t.After(dtLast) || t.Nanosecond()%int(time.Millisecond) != 0 {
		return nil, outOfRange("DATE_AND_TIME", "%s", t.Format(time.RFC3339Nano))
	}
	return []byte{
		toBCD(t.Year() % 100), toBCD(int(t.Month())), toBCD(t.Day()),
		toBCD(t.Hour()), toBCD(t.Minute()), toBCD(t.Second()),
		toBCD(ms / 10), byte(ms%10)<<4 | weekday(t),
	}, nil
}

// ParseDTL decodes a DTL, 1970-01-01 to 2262-04-11-23:47:16.854775807, as a
// time in UTC. The weekday follows from the date and is not checked.
func ParseDTL(data []byte) (time.Time, error) {
	if err := wantLen("DTL", data, 12); err != nil {
		return time.Time{}, err
	}
	nano := binary.BigEndian.Uint32(data[8:])
	if nano >= uint32(time.Second) {
		return time.Time{}, outOfRange("DTL", "%d ns", nano)
	}
	t, exists := civil(int(binary.BigEndian.Uint16(data)), int(data[2]), int(data[3]),
		int(data[5]), int(data[6]), int(data[7]), int(nano))
	if !exists || t.Before(ldtEpoch) || t.After(ldtLast) {
		return time.Time{}, outOfRange("DTL", "16#% X", data)
	}
	return t, nil
}

// EncodeDTL encodes the date and clock of val as a DTL, with its weekday. It
// refuses a val outside 1970-01-01 to 2262-04-11-23:47:16.854775807.
func EncodeDTL(val time.Time) ([]byte, error) {
	t := wallClock(val)
	if t.Before(ldtEpoch) || t.After(ldtLast) {
		return nil, outOfRange("DTL", "%s", t.Format(time.RFC3339Nano))
	}
	buf := binary.BigEndian.AppendUint16(make([]byte, 0, 12), uint16(t.Year()))
	buf = append(buf, byte(t.Month()), byte(t.Day()), weekday(t),
		byte(t.Hour()), byte(t.Minute()), byte(t.Second()))
	return binary.BigEndian.AppendUint32(buf, uint32(t.Nanosecond())), nil
}

// ParseLDT decodes a DATE_AND_LTIME: nanoseconds since 1970-01-01, as a time in
// UTC (S7-1500). A negative number is refused.
func ParseLDT(data []byte) (time.Time, error) {
	v, err := parse64("LDT", data)
	if err != nil {
		return time.Time{}, err
	}
	if v > math.MaxInt64 {
		return time.Time{}, outOfRange("LDT", "16#%016X", v)
	}
	return time.Unix(0, int64(v)).UTC(), nil
}

// EncodeLDT encodes the date and clock of val as a DATE_AND_LTIME (S7-1500). It
// refuses a val outside 1970-01-01 to 2262-04-11-23:47:16.854775807.
func EncodeLDT(val time.Time) ([]byte, error) {
	t := wallClock(val)
	if t.Before(ldtEpoch) || t.After(ldtLast) {
		return nil, outOfRange("LDT", "%s", t.Format(time.RFC3339Nano))
	}
	return EncodeLInt(t.UnixNano()), nil
}
