// SPDX-License-Identifier: MIT

package startval

import (
	"errors"
	"strconv"
	"strings"
)

// farthest is a power of ten that no float64 comes near to. They end at 308 and -324.
const farthest = 400

// Decimal takes a decimal number apart, such as -12.50e3: it is sign, then 0.digits times ten
// to the power of power. The digits have no zero at either end, and are empty for zero. The
// text has to be one that strconv.ParseFloat takes, without base sixteen, underscores and
// names. ok is false when the number is far too large, or far too near to zero, for a
// float64. Then nobody has to work with its power.
//
// It is here because ParseFloat reads the first digits of a long exponent only: it takes
// 0.0...01e100000000 with 10,000 digits for 1.
func Decimal(text string) (sign, digits string, power int, ok bool) {
	mantissa, exponent, _ := strings.Cut(strings.ToLower(text), "e")
	if strings.HasPrefix(mantissa, "-") {
		sign = "-"
	}
	whole, fraction, _ := strings.Cut(strings.TrimLeft(mantissa, "+-"), ".")
	all := strings.TrimLeft(whole+fraction, "0")
	digits = strings.TrimRight(all, "0")
	if digits == "" {
		return sign, "", 0, true // whatever its power
	}
	var n int64
	if exponent != "" {
		var err error
		if n, err = strconv.ParseInt(exponent, 10, 64); err != nil { // it has too many digits
			return sign, digits, 0, false
		}
	}
	// len(all) - len(fraction) is where the first digit stands. No text is long enough to
	// bring an exponent near the ends of an int64 back.
	n += int64(len(all) - len(fraction))
	if n < -farthest || n > farthest {
		return sign, digits, 0, false
	}
	return sign, digits, int(n), true
}

// Float returns the float32 or float64, by size, that is nearest to a decimal number. The
// error is that of strconv.ParseFloat.
func Float(text string, size int) (float64, error) {
	if _, err := strconv.ParseFloat(text, size); errors.Is(err, strconv.ErrSyntax) {
		return 0, err
	}
	sign, digits, power, ok := Decimal(text)
	if !ok {
		return 0, strconv.ErrRange
	}
	return strconv.ParseFloat(sign+"0."+digits+"e"+strconv.Itoa(power), size)
}
