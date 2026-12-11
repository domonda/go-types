package money

import (
	"database/sql"
	"database/sql/driver"
	"encoding"
	"encoding/binary"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"math/bits"
	"slices"
	"strconv"
	"strings"

	"github.com/invopop/jsonschema"

	"github.com/domonda/go-types/float"
	"github.com/domonda/go-types/internal"
	"github.com/domonda/go-types/nullable"
	"github.com/domonda/go-types/strutil"
)

// Implemented interfaces
var (
	_ fmt.Stringer               = DecimalAmount{}
	_ fmt.GoStringer             = DecimalAmount{}
	_ fmt.Formatter              = DecimalAmount{}
	_ driver.Valuer              = DecimalAmount{}
	_ sql.Scanner                = (*DecimalAmount)(nil)
	_ json.Marshaler             = DecimalAmount{}
	_ json.Unmarshaler           = (*DecimalAmount)(nil)
	_ encoding.TextMarshaler     = DecimalAmount{}
	_ encoding.TextUnmarshaler   = (*DecimalAmount)(nil)
	_ encoding.BinaryMarshaler   = DecimalAmount{}
	_ encoding.BinaryUnmarshaler = (*DecimalAmount)(nil)
)

// RoundingMode selects how a value that cannot be represented exactly at the
// target scale is rounded. It is used by DecimalAmount operations that may
// round (RoundToDecimals, RoundToCents, RoundToInt, Mul/Div, CentAmount),
// Amount.CentAmount, Amount.DecimalAmount, and ParseCentAmount.
type RoundingMode uint8

const (
	// RoundHalfAwayFromZero rounds to nearest, ties away from zero (0.5 → 1,
	// -0.5 → -1). As the zero value of RoundingMode it is the conventional
	// default for commercial rounding.
	RoundHalfAwayFromZero RoundingMode = iota
	// RoundHalfToEven rounds to nearest, ties to the even neighbor (banker's
	// rounding: 0.5 → 0, 1.5 → 2).
	RoundHalfToEven
	// RoundHalfUp rounds to nearest, ties toward positive infinity.
	RoundHalfUp
	// RoundHalfDown rounds to nearest, ties toward negative infinity.
	RoundHalfDown
	// RoundDown rounds toward zero (truncates).
	RoundDown
	// RoundUp rounds away from zero.
	RoundUp
	// RoundFloor rounds toward negative infinity.
	RoundFloor
	// RoundCeil rounds toward positive infinity.
	RoundCeil
)

// String implements fmt.Stringer.
func (m RoundingMode) String() string {
	switch m {
	case RoundHalfAwayFromZero:
		return "RoundHalfAwayFromZero"
	case RoundHalfToEven:
		return "RoundHalfToEven"
	case RoundHalfUp:
		return "RoundHalfUp"
	case RoundHalfDown:
		return "RoundHalfDown"
	case RoundDown:
		return "RoundDown"
	case RoundUp:
		return "RoundUp"
	case RoundFloor:
		return "RoundFloor"
	case RoundCeil:
		return "RoundCeil"
	default:
		return fmt.Sprintf("Unknown rounding mode: %d", uint8(m))
	}
}

// DecimalAmount is an exact fixed-point monetary amount stored in a single int64.
//
// The value equals Coefficient × 10^-Scale. Both are packed into one int64:
// the low 5 bits hold the scale (number of decimal places, 0..MaxDecimalAmountScale)
// and the high 59 bits hold the two's-complement signed coefficient
// (range ±(2^58-1), roughly 18 significant decimal digits).
//
// Finite values are exact: unlike Amount, which is a float64, values like 0.10
// carry no rounding error. The per-value scale is preserved, so 1.50 (scale 2)
// and 1.5 (scale 1) are distinct representations of the same value; use Equal or
// Cmp for value comparison rather than the == operator, which compares the
// packed bits.
//
// DecimalAmount also has the non-finite states NaN, +Inf and -Inf, encoded with
// the otherwise-unused scale value 31. Arithmetic never panics on overflow or
// division by zero: overflow yields ±Inf, x/0 yields ±Inf (or NaN for 0/0), and
// NaN propagates like IEEE floating point. Use Valid/IsFinite/IsNaN/IsInf to
// test, mirroring Amount, except that IsInf takes a sign argument.
// (Explicit misuse — an out-of-range scale or decimals argument, or an
// out-of-range coefficient passed to NewDecimalAmount — still panics.)
//
// The zero value is a valid finite amount of 0 with scale 0.
type DecimalAmount struct {
	packed int64
}

// NullableDecimalAmount is a nullable DecimalAmount whose zero value is NULL.
type NullableDecimalAmount = nullable.Type[DecimalAmount]

// NullableDecimalAmountFromPtr returns a NullableDecimalAmount from a pointer,
// using nil as the null value.
func NullableDecimalAmountFromPtr(ptr *DecimalAmount) NullableDecimalAmount {
	return nullable.TypeFromPtr(ptr)
}

const (
	// MaxDecimalAmountScale is the maximum number of decimal places a
	// DecimalAmount can represent. It is bounded by the largest power of ten
	// that fits in an int64 (10^18, used to rescale coefficients) and by the
	// ~18 significant digits of the 59-bit coefficient. The 5 scale bits could
	// encode up to 31, but scales above 18 add no usable precision, so raising
	// this limit later would be a backward-compatible change.
	MaxDecimalAmountScale = 18

	scaleBits = 5
	scaleMask = 1<<scaleBits - 1 // low 5 bits

	// nonFiniteScale is the reserved scale value (31, the top of the 5-bit
	// field) that tags NaN and ±Inf. The coefficient sign then selects the
	// kind: +1 → +Inf, -1 → -Inf, 0 → NaN.
	nonFiniteScale = scaleMask

	// The coefficient range is kept symmetric (excluding the extreme -2^58) so
	// that Neg and Abs never overflow a valid value.
	maxDecimalAmountCoefficient = 1<<(63-scaleBits) - 1 // 2^58 - 1
	minDecimalAmountCoefficient = -maxDecimalAmountCoefficient

	// maxDecimalAmountDigits is the number of decimal digits of
	// maxDecimalAmountCoefficient (288230376151711743). A digit string longer
	// than this can never fit the coefficient, which is what the parser uses to
	// decide when a trailing zero has to be stripped.
	maxDecimalAmountDigits = 18
)

// decimalPow10[i] == 10^i for i in 0..MaxDecimalAmountScale.
// 10^18 is the largest power of ten that fits in an int64.
var decimalPow10 = [MaxDecimalAmountScale + 1]int64{
	1,
	10,
	100,
	1000,
	10000,
	100000,
	1000000,
	10000000,
	100000000,
	1000000000,
	10000000000,
	100000000000,
	1000000000000,
	10000000000000,
	100000000000000,
	1000000000000000,
	10000000000000000,
	100000000000000000,
	1000000000000000000,
}

// packDecimalAmount builds a DecimalAmount from a coefficient and an
// already-validated scale (0..MaxDecimalAmountScale), panicking if the
// coefficient exceeds the representable 59-bit range.
func packDecimalAmount(coefficient int64, scale int) DecimalAmount {
	if coefficient < minDecimalAmountCoefficient || coefficient > maxDecimalAmountCoefficient {
		panic(fmt.Sprintf("money.DecimalAmount coefficient %d overflows the representable range [%d, %d]", coefficient, minDecimalAmountCoefficient, maxDecimalAmountCoefficient))
	}
	return DecimalAmount{packed: coefficient<<scaleBits | int64(scale)}
}

// NewDecimalAmount returns a DecimalAmount equal to coefficient × 10^-scale.
// It panics if scale is not in [0, MaxDecimalAmountScale] or if coefficient is
// outside the representable range of roughly ±2.88×10^17.
func NewDecimalAmount(coefficient int64, scale int) DecimalAmount {
	if scale < 0 || scale > MaxDecimalAmountScale {
		panic(fmt.Sprintf("money.NewDecimalAmount scale %d out of range [0, %d]", scale, MaxDecimalAmountScale))
	}
	return packDecimalAmount(coefficient, scale)
}

// DecimalAmountConvertible lists the types DecimalAmountFrom converts from:
// the integer and floating point types and the float64-based Amount and Rate.
type DecimalAmountConvertible interface {
	int | int8 | int16 | int32 | int64 |
		uint | uint8 | uint16 | uint32 | uint64 |
		float32 | float64 | Amount | Rate
}

// DecimalAmountFrom returns value as a DecimalAmount without losing any
// precision of the source type.
//
// An integer converts exactly with scale 0. A floating point value (float32,
// float64, Amount, Rate) converts to the shortest decimal representation that
// round-trips to the same value, so no float precision is lost; a value whose
// shortest representation needs more than MaxDecimalAmountScale fractional
// digits is rounded half away from zero at that scale. NaN and ±Inf map to
// the corresponding non-finite DecimalAmount, and a value outside the
// representable range maps to ±Inf.
func DecimalAmountFrom[T DecimalAmountConvertible](value T) DecimalAmount {
	switch v := any(value).(type) {
	case int:
		return decimalFromInt64(int64(v))
	case int8:
		return decimalFromInt64(int64(v))
	case int16:
		return decimalFromInt64(int64(v))
	case int32:
		return decimalFromInt64(int64(v))
	case int64:
		return decimalFromInt64(v)
	case uint:
		return decimalFromUint64(uint64(v))
	case uint8:
		return decimalFromInt64(int64(v))
	case uint16:
		return decimalFromInt64(int64(v))
	case uint32:
		return decimalFromInt64(int64(v))
	case uint64:
		return decimalFromUint64(v)
	case float32:
		return decimalFromFloatShortest(float64(v), 32)
	case float64:
		return decimalFromFloatShortest(v, 64)
	case Amount:
		return decimalFromFloatShortest(float64(v), 64)
	case Rate:
		return decimalFromFloatShortest(float64(v), 64)
	default:
		panic("unreachable: DecimalAmountConvertible covers all cases")
	}
}

// decimalFromInt64 returns i at scale 0, or ±Inf if i is outside the
// representable coefficient range.
func decimalFromInt64(i int64) DecimalAmount {
	if i < minDecimalAmountCoefficient || i > maxDecimalAmountCoefficient {
		return decimalInf(i < 0)
	}
	return packDecimalAmount(i, 0)
}

// decimalFromUint64 returns u at scale 0, or +Inf if u is outside the
// representable coefficient range.
func decimalFromUint64(u uint64) DecimalAmount {
	if u > uint64(maxDecimalAmountCoefficient) {
		return decimalInf(false)
	}
	return packDecimalAmount(int64(u), 0) //#nosec G115 -- u is a bounded coefficient magnitude
}

// DecimalAmountNaN returns the not-a-number DecimalAmount.
func DecimalAmountNaN() DecimalAmount {
	return DecimalAmount{packed: nonFiniteScale}
}

// DecimalAmountInf returns positive infinity if sign >= 0, negative infinity
// otherwise.
func DecimalAmountInf(sign int) DecimalAmount {
	return decimalInf(sign < 0)
}

// decimalInf returns -Inf if negative, +Inf otherwise.
func decimalInf(negative bool) DecimalAmount {
	coeff := int64(1)
	if negative {
		coeff = -1
	}
	return DecimalAmount{packed: coeff<<scaleBits | nonFiniteScale}
}

// IsFinite reports whether the amount is a finite number (not NaN or ±Inf).
func (a DecimalAmount) IsFinite() bool {
	return int(a.packed&scaleMask) <= MaxDecimalAmountScale
}

// Valid reports whether the amount is finite. It mirrors Amount.Valid.
func (a DecimalAmount) Valid() bool {
	return a.IsFinite()
}

// IsNaN reports whether the amount is the not-a-number value.
func (a DecimalAmount) IsNaN() bool {
	return !a.IsFinite() && a.Coefficient() == 0
}

// IsInf reports whether the amount is an infinity of the given sign:
// sign > 0 tests +Inf, sign < 0 tests -Inf, sign == 0 tests either.
func (a DecimalAmount) IsInf(sign int) bool {
	if a.IsFinite() {
		return false
	}
	c := a.Coefficient()
	switch {
	case sign > 0:
		return c > 0
	case sign < 0:
		return c < 0
	default:
		return c != 0
	}
}

// ParseDecimalAmount parses an exact fixed-point amount from str using the same
// locale-aware separator detection as float.ParseDetails, so both "1,234.56"
// and "1.234,56" parse to 1234.56. Unlike ParseAmount it is exact: the
// coefficient is taken directly from the digits of str without a float64
// round-trip, so values like 99999999999999.99 keep their last cent.
//
// Like ParseAmount, a lone '.' or ',' is treated as a decimal separator,
// not a thousands separator: "1,000" parses to 1.000 (== 1), not 1000.
// Pass acceptedDecimals to reject such ambiguous inputs. The apostrophe and
// the space are only ever thousands separators, so "1'000" and "1 000"
// parse to 1000, and one that can't separate thousands, like in "1'5",
// is an error.
//
// The tokens "NaN", "Inf"/"+Inf"/"Infinity" and "-Inf"/"-Infinity" parse to the
// corresponding non-finite values. They are errors if acceptedDecimals are
// passed, because a non-finite value has no decimals that could be accepted.
//
// Scientific notation like "1.5e2" is accepted and applied exactly by shifting
// the scale, because JSON numbers and PostgreSQL float8 output may use it.
// Redundant trailing zeros of the mantissa are dropped when, and only when, the
// value would otherwise not fit, so the BigDecimal-style "1000000000000000000e-18"
// parses as 1 while "1.50" keeps its cent precision. What has to be in range is
// the value: "1e-19" is rejected because it needs 19 decimal places, while
// "10e-19" (== 1e-18) is accepted. A zero keeps the decimal places written in
// its mantissa, since an exponent cannot add precision to it.
//
// The mantissa's own decimal places are capped at MaxDecimalAmountScale before
// the exponent is applied, so "0.0000000000000000001e1" is rejected even though
// it equals the representable 1e-18.
//
// Whitespace is only allowed around the whole number, not between the exponent
// marker and its digits.
//
// If acceptedDecimals is non-empty, the number of decimal places of the result
// must be one of the listed values. Note that this differs from ParseAmount,
// which matches against the decimal places written in the string: for "1.5e2"
// ParseDecimalAmount accepts 0 and ParseAmount accepts 1.
//
// An error is returned if the value needs more than MaxDecimalAmountScale
// decimal places or does not fit the coefficient range.
func ParseDecimalAmount[S ~string](str S, acceptedDecimals ...int) (DecimalAmount, error) {
	// Trim once here so that no later step has to cope with padding. This uses
	// the same trimming as float.ParseDetails, which also strips the BOM and
	// zero-width runes that CSV and spreadsheet exports carry, so the exponent
	// form is no stricter about them than the plain form. It also keeps the
	// exponent grammar strict: after trimming, any remaining space next to the
	// exponent digits is a syntax error rather than padding, which makes
	// "1e 2" invalid just like "1 e2" already is.
	s := strutil.TrimSpace(string(str))
	// The long "Infinity" spellings are not recognized by float.ParseDetails but
	// are the PostgreSQL numeric literals emitted by Value.
	switch s {
	case "Infinity", "+Infinity", "-Infinity":
		if len(acceptedDecimals) > 0 {
			return DecimalAmount{}, errNonFiniteNotAccepted(s, acceptedDecimals)
		}
		return decimalInf(s == "-Infinity"), nil
	}
	// The exponent has to be split off before parsing because the coefficient is
	// built from all digit runes of the mantissa, which must not include the
	// exponent digits, and because a negative exponent sign must not be mistaken
	// for the sign of the value.
	mantissa, exponent, err := splitDecimalExponent(s, "money.DecimalAmount")
	if err != nil {
		return DecimalAmount{}, err
	}
	f, _, _, decimals, err := float.ParseDetails(mantissa)
	if err != nil {
		return DecimalAmount{}, err
	}
	if strings.ContainsAny(mantissa, "eE") {
		// float.ParseDetails accepts exponent forms that splitDecimalExponent
		// does not recognize, like "1e1e1" or "1 e3". Their digits would end up
		// in the coefficient, so reject them instead of parsing them wrongly.
		return DecimalAmount{}, fmt.Errorf("money.DecimalAmount value %q has a malformed exponent", s)
	}
	if len(acceptedDecimals) > 0 && (math.IsNaN(f) || math.IsInf(f, 0)) {
		return DecimalAmount{}, errNonFiniteNotAccepted(s, acceptedDecimals)
	}
	if math.IsNaN(f) {
		return DecimalAmountNaN(), nil
	}
	if math.IsInf(f, 0) {
		return decimalInf(math.Signbit(f)), nil
	}
	if decimals > MaxDecimalAmountScale {
		return DecimalAmount{}, fmt.Errorf("money.DecimalAmount supports at most %d decimal places but %q has %d", MaxDecimalAmountScale, s, decimals)
	}
	// The coefficient is exactly the sequence of all digit runes of the mantissa
	// and decimals (from ParseDetails) is the matching scale.
	// Leading zeros carry no value, so the significant digits are what has to
	// fit the coefficient.
	digits := strings.TrimLeft(decimalDigitsOf(mantissa), "0")
	// value == digits · 10^-decimals · 10^exponent
	scale := decimals - exponent
	if digits == "" {
		// A zero carries no precision, so an exponent cannot add any: keep the
		// decimal places actually written in the mantissa. Otherwise "0e-1000"
		// would land at MaxDecimalAmountScale and fail an acceptedDecimals
		// check that the identical "0" passes.
		digits, scale = "0", decimals
	}
	// Dropping a trailing zero and decrementing the scale is exactly
	// value-preserving, so it is the way to bring an otherwise unrepresentable
	// value into range. Arbitrary-precision decimal serializers (Java's
	// BigDecimal among them) preserve the unscaled value's trailing zeros and
	// emit forms like "1000000000000000000e-18", which is just 1. Strip only
	// while the significant digits cannot fit, so a meaningful trailing zero
	// keeps its scale: "1.50" must stay coefficient 150 at scale 2.
	for len(digits) > maxDecimalAmountDigits && strings.HasSuffix(digits, "0") {
		digits = digits[:len(digits)-1]
		scale--
	}
	coefficient, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return DecimalAmount{}, fmt.Errorf("money.DecimalAmount value %q is too large: %w", s, err)
	}
	if strings.ContainsRune(mantissa, '-') {
		coefficient = -coefficient
	}
	// The same stripping again, now that the coefficient is known numerically.
	// A digit count within maxDecimalAmountDigits can still exceed the 59-bit
	// coefficient range, and the scale can still be too large.
	for coefficient != 0 && coefficient%10 == 0 &&
		(scale > MaxDecimalAmountScale ||
			coefficient < minDecimalAmountCoefficient ||
			coefficient > maxDecimalAmountCoefficient) {
		coefficient /= 10
		scale--
	}
	if scale > MaxDecimalAmountScale {
		return DecimalAmount{}, fmt.Errorf("money.DecimalAmount supports at most %d decimal places but %q needs %d", MaxDecimalAmountScale, s, scale)
	}
	// A negative scale is folded into the coefficient, which may overflow.
	for ; scale < 0; scale++ {
		if coefficient < minDecimalAmountCoefficient/10 || coefficient > maxDecimalAmountCoefficient/10 {
			return DecimalAmount{}, fmt.Errorf("money.DecimalAmount value %q does not fit the representable range", s)
		}
		coefficient *= 10
	}
	if coefficient < minDecimalAmountCoefficient || coefficient > maxDecimalAmountCoefficient {
		return DecimalAmount{}, fmt.Errorf("money.DecimalAmount value %q does not fit the representable range", s)
	}
	if len(acceptedDecimals) > 0 && !slices.Contains(acceptedDecimals, scale) {
		return DecimalAmount{}, fmt.Errorf("parsing %q returned %d decimals which is not in the accepted list %v", s, scale, acceptedDecimals)
	}
	return packDecimalAmount(coefficient, scale), nil
}

// maxDecimalExponent bounds the scientific-notation exponent accepted by
// ParseDecimalAmount, keeping the scale arithmetic trivially in int range.
// Any exponent this large is far outside the representable value range anyway,
// since the coefficient holds under 18 significant digits.
const maxDecimalExponent = 1000

// splitDecimalExponent splits an optional scientific-notation suffix ('e' or 'E'
// followed by an optionally signed decimal integer) off str and returns the
// mantissa and the exponent value. A str without such a suffix is returned
// unchanged with a zero exponent. str is expected to be trimmed already, so
// whitespace next to the exponent digits is rejected rather than ignored.
// typeName names the money type in the error messages, since both
// ParseDecimalAmount and ParseCentAmount share this helper.
func splitDecimalExponent(str, typeName string) (mantissa string, exponent int, err error) {
	i := strings.LastIndexAny(str, "eE")
	// Only an 'e' directly after a digit marks an exponent. Without this check
	// any word containing an 'e' would be reported as a bad exponent instead of
	// getting the number parser's own error message.
	if i <= 0 || str[i-1] < '0' || str[i-1] > '9' {
		return str, 0, nil
	}
	// The strconv error is not wrapped: it would quote the exponent substring a
	// second time on top of the %q below, and the input is untrusted and may be
	// arbitrarily long.
	exponent, err = strconv.Atoi(str[i+1:])
	if err != nil {
		return "", 0, fmt.Errorf("%s value %q has an invalid exponent", typeName, str)
	}
	if exponent < -maxDecimalExponent || exponent > maxDecimalExponent {
		return "", 0, fmt.Errorf("%s value %q has an exponent outside ±%d", typeName, str, maxDecimalExponent)
	}
	return str[:i], exponent, nil
}

// Coefficient returns the unscaled integer value; the finite amount equals
// Coefficient × 10^-Scale. It is only meaningful when IsFinite is true.
func (a DecimalAmount) Coefficient() int64 {
	return a.packed >> scaleBits // arithmetic shift preserves the sign
}

// Scale returns the number of decimal places (0..MaxDecimalAmountScale).
// It is only meaningful when IsFinite is true.
func (a DecimalAmount) Scale() int {
	return int(a.packed & scaleMask)
}

// Ptr returns a pointer to a copy of the amount.
func (a DecimalAmount) Ptr() *DecimalAmount {
	return &a
}

// Nullable returns the amount wrapped in a non-null NullableDecimalAmount.
func (a DecimalAmount) Nullable() NullableDecimalAmount {
	return nullable.TypeFrom(a)
}

// Float returns the amount as a float64, which may lose precision.
// The non-finite states map to their float64 equivalents (NaN, ±Inf).
func (a DecimalAmount) Float() float64 {
	if !a.IsFinite() {
		switch {
		case a.IsNaN():
			return math.NaN()
		case a.Signbit():
			return math.Inf(-1)
		default:
			return math.Inf(1)
		}
	}
	return float64(a.Coefficient()) / float64(decimalPow10[a.Scale()])
}

// Amount returns the amount as a float64-based money.Amount,
// which may lose precision. See Float.
func (a DecimalAmount) Amount() Amount {
	return Amount(a.Float())
}

// CentAmount returns the amount rounded to whole cents with the given
// rounding mode as CentAmount. It returns an error for a non-finite amount and
// for an amount outside of the CentAmount range, because CentAmount has no
// non-finite states.
//
// The cents are computed from the coefficient and scale directly instead of
// through RoundToCents, whose scale 2 result would have to fit the narrower
// DecimalAmount coefficient range. So the whole CentAmount range is reachable:
// NewDecimalAmount(30_000_000_000_000_000, 0) converts to 3e18 cents.
func (a DecimalAmount) CentAmount(rounding RoundingMode) (CentAmount, error) {
	if !a.IsFinite() {
		return 0, fmt.Errorf("can't convert non-finite money.DecimalAmount %s to money.CentAmount", a)
	}
	coefficient, scale := a.Coefficient(), a.Scale()
	negative := coefficient < 0
	magnitude := abs64(coefficient)
	switch {
	case scale < 2:
		// Padding to cents is the only direction that can leave the range
		hi, lo := bits.Mul64(magnitude, pow10u(2-scale))
		if hi != 0 {
			return 0, fmt.Errorf("money.DecimalAmount %s overflows money.CentAmount", a)
		}
		magnitude = lo
	case scale > 2:
		divisor := pow10u(scale - 2)
		quotient, remainder := magnitude/divisor, magnitude%divisor
		if roundUpMagnitude(rounding, quotient, remainder, divisor, negative) {
			quotient++
		}
		magnitude = quotient
	}
	if magnitude > uint64(MaxCentAmount) {
		return 0, fmt.Errorf("money.DecimalAmount %s overflows money.CentAmount", a)
	}
	cents := CentAmount(magnitude) //#nosec G115 -- bounded by the check above
	if negative {
		cents = -cents
	}
	return cents, nil
}

// Sign returns -1 if the amount is negative, +1 if positive and 0 if zero.
// -Inf returns -1, +Inf returns +1 and NaN returns 0.
func (a DecimalAmount) Sign() int {
	switch c := a.Coefficient(); {
	case c < 0:
		return -1
	case c > 0:
		return +1
	default:
		return 0
	}
}

// IsZero returns whether the amount is exactly finite zero.
func (a DecimalAmount) IsZero() bool {
	return a.IsFinite() && a.Coefficient() == 0
}

// Signbit reports whether the amount is negative (including -Inf).
func (a DecimalAmount) Signbit() bool {
	return a.Coefficient() < 0
}

// Abs returns the absolute value of the amount, keeping its scale.
// Abs(±Inf) is +Inf and Abs(NaN) is NaN.
func (a DecimalAmount) Abs() DecimalAmount {
	if !a.IsFinite() {
		if a.IsNaN() {
			return a
		}
		return decimalInf(false)
	}
	if c := a.Coefficient(); c < 0 {
		return packDecimalAmount(-c, a.Scale())
	}
	return a
}

// Neg returns the amount with its sign inverted, keeping its scale.
// Neg(±Inf) flips the infinity and Neg(NaN) is NaN.
func (a DecimalAmount) Neg() DecimalAmount {
	if !a.IsFinite() {
		if a.IsNaN() {
			return a
		}
		return decimalInf(!a.Signbit())
	}
	return packDecimalAmount(-a.Coefficient(), a.Scale())
}

// Cmp compares a and b by value, ignoring their scales, and returns
// -1 if a < b, +1 if a > b and 0 if they are equal, so 1.50 and 1.5 compare as
// equal. Non-finite values form a total order -Inf < finite < +Inf < NaN; in
// particular Cmp treats two NaNs as equal (unlike IEEE floating point) so that
// DecimalAmount values sort deterministically.
func (a DecimalAmount) Cmp(b DecimalAmount) int {
	if a.IsFinite() && b.IsFinite() {
		as, bs := a.Scale(), b.Scale()
		if as == bs {
			switch ac, bc := a.Coefficient(), b.Coefficient(); {
			case ac < bc:
				return -1
			case ac > bc:
				return +1
			default:
				return 0
			}
		}
		// Different scales: compare a.coeff·10^b.scale vs b.coeff·10^a.scale.
		// Both cross-products fit in 128 bits (coeff ≤ 2^58, 10^scale ≤ 10^18),
		// so compare signs first, then magnitudes with 128-bit integers.
		ac, bc := a.Coefficient(), b.Coefficient()
		if sa, sb := signOf(ac), signOf(bc); sa != sb {
			if sa < sb {
				return -1
			}
			return +1
		} else if sa == 0 {
			return 0 // both zero
		}
		aHi, aLo := bits.Mul64(abs64(ac), pow10u(bs))
		bHi, bLo := bits.Mul64(abs64(bc), pow10u(as))
		cmp := cmpUint128(aHi, aLo, bHi, bLo)
		if ac < 0 {
			cmp = -cmp // both negative: larger magnitude is the smaller value
		}
		return cmp
	}
	switch ra, rb := a.orderRank(), b.orderRank(); {
	case ra < rb:
		return -1
	case ra > rb:
		return +1
	default:
		return 0
	}
}

// orderRank maps a value to its position in the total order used by Cmp when at
// least one operand is non-finite: -Inf < finite < +Inf < NaN.
func (a DecimalAmount) orderRank() int {
	switch {
	case a.IsNaN():
		return 2
	case a.IsInf(1):
		return 1
	case a.IsInf(-1):
		return -1
	default:
		return 0
	}
}

// Equal reports whether a and b represent the same value, ignoring scale.
// It differs from the == operator, which compares the packed representation:
// NewDecimalAmount(150, 2) == NewDecimalAmount(15, 1) is false, while their
// Equal is true.
func (a DecimalAmount) Equal(b DecimalAmount) bool {
	return a.Cmp(b) == 0
}

// Add returns a + b. The result scale is the larger of the two scales, reduced
// only when needed to keep the exact sum representable (so x + 0 is always x).
// Overflow of the integer part yields ±Inf; +Inf + -Inf and any NaN operand
// yield NaN.
func (a DecimalAmount) Add(b DecimalAmount) DecimalAmount {
	if r, ok := addNonFinite(a, b); ok {
		return r
	}
	ca, cb := a.Coefficient(), b.Coefficient()
	scale := a.Scale()
	if bs := b.Scale(); bs > scale {
		scale = bs
	}
	// Align both to the common scale in 128-bit magnitudes (padding can exceed
	// the 59-bit coefficient range, so int64 is not wide enough) and add with
	// sign. Computing the true sum first — instead of rejecting a padded operand
	// — lets near-cancelling terms produce a small, representable result.
	negA, negB := ca < 0, cb < 0
	aHi, aLo := bits.Mul64(abs64(ca), pow10u(scale-a.Scale()))
	bHi, bLo := bits.Mul64(abs64(cb), pow10u(scale-b.Scale()))
	var sumHi, sumLo uint64
	var negSum bool
	if negA == negB {
		sumHi, sumLo = addU128(aHi, aLo, bHi, bLo)
		negSum = negA
	} else if cmpUint128(aHi, aLo, bHi, bLo) >= 0 {
		sumHi, sumLo = subU128(aHi, aLo, bHi, bLo)
		negSum = negA
	} else {
		sumHi, sumLo = subU128(bHi, bLo, aHi, aLo)
		negSum = negB
	}
	return packReduced(sumHi, sumLo, scale, negSum)
}

// packReduced packs the 128-bit magnitude (hi, lo) at scale, reducing the
// scale by stripping exact trailing zeros while the magnitude exceeds the
// coefficient range; only a genuinely too-large integer part (indivisible by
// 10) overflows to ±Inf. No rounding is performed.
func packReduced(hi, lo uint64, scale int, negative bool) DecimalAmount {
	for scale > 0 && (hi != 0 || lo > uint64(maxDecimalAmountCoefficient)) {
		quoHi, quoLo, rem := div128by64(hi, lo, 10)
		if rem != 0 {
			break
		}
		hi, lo, scale = quoHi, quoLo, scale-1
	}
	if hi != 0 || lo > uint64(maxDecimalAmountCoefficient) {
		return decimalInf(negative)
	}
	coeff := int64(lo) //#nosec G115 -- lo is a bounded coefficient magnitude
	if negative {
		coeff = -coeff
	}
	return packDecimalAmount(coeff, scale)
}

// Sub returns a - b. The result scale is the larger of the two scales.
// Overflow yields ±Inf and NaN operands propagate; see Add.
func (a DecimalAmount) Sub(b DecimalAmount) DecimalAmount {
	return a.Add(b.Neg())
}

// MulInt returns a multiplied by the integer n, keeping a's scale. The scale
// is reduced only when needed to keep the exact product representable;
// overflow of the integer part yields ±Inf. A NaN receiver yields NaN and
// ±Inf × 0 yields NaN.
func (a DecimalAmount) MulInt(n int) DecimalAmount {
	return a.MulInt64(int64(n))
}

// MulInt64 returns a multiplied by the integer n, keeping a's scale. The scale
// is reduced only when needed to keep the exact product representable;
// overflow of the integer part yields ±Inf. A NaN receiver yields NaN and
// ±Inf × 0 yields NaN.
func (a DecimalAmount) MulInt64(n int64) DecimalAmount {
	if !a.IsFinite() {
		switch {
		case a.IsNaN():
			return a
		case n == 0:
			return DecimalAmountNaN()
		default:
			return decimalInf(a.Signbit() != (n < 0))
		}
	}
	ca := a.Coefficient()
	hi, lo := bits.Mul64(abs64(ca), abs64(n))
	return packReduced(hi, lo, a.Scale(), (ca < 0) != (n < 0))
}

// MultipliedByRate returns the amount multiplied by the float64 Rate.
// Like Amount.CentAmount it uses the shortest decimal representation of the
// rate, so 3.00 times 0.145 is exactly 0.435, which RoundToCents rounds to
// 0.44, and not the 0.43499999999999994 of a float64 product. The product is
// computed with Mul and returned without trailing zeros. It is exact unless
// it needs more than MaxDecimalAmountScale decimal places, then Mul rounds
// it half away from zero, so rounding it again, like to cents, can differ
// by one from rounding the exact product. A rate whose
// shortest decimal needs more than MaxDecimalAmountScale decimal places or
// doesn't fit the coefficient range is multiplied in float64 precision.
// Round to the final precision afterwards, e.g. with RoundToCents.
// A non-finite product yields the corresponding NaN or ±Inf.
func (a DecimalAmount) MultipliedByRate(rate Rate) DecimalAmount {
	if r, ok := exactDecimalFromFloat(float64(rate)); ok {
		return a.Mul(r, RoundHalfAwayFromZero).withoutTrailingZeros()
	}
	return decimalFromFloatShortest(a.Float()*float64(rate), 64)
}

// DividedByRate returns the amount divided by the float64 Rate, computed with
// Div by the shortest decimal representation of the rate like
// MultipliedByRate, so a quotient that doesn't terminate is rounded half away
// from zero at the largest scale that fits. Division by a zero rate yields
// ±Inf (or NaN for 0/0), with the sign of a negative zero rate.
func (a DecimalAmount) DividedByRate(rate Rate) DecimalAmount {
	// A zero rate is divided in float64, because the decimal zero
	// has no sign and dividing by -0 must give -Inf for a positive amount
	if r, ok := exactDecimalFromFloat(float64(rate)); ok && rate != 0 {
		return a.Div(r, RoundHalfAwayFromZero).withoutTrailingZeros()
	}
	return decimalFromFloatShortest(a.Float()/float64(rate), 64)
}

// Percentage returns the amount multiplied by (percent / 100), computed
// exactly with the shortest decimal representation of percent like
// MultipliedByRate.
func (a DecimalAmount) Percentage(percent float64) DecimalAmount {
	if p, ok := exactDecimalFromFloat(percent); ok && p.Scale()+2 <= MaxDecimalAmountScale {
		return a.Mul(packDecimalAmount(p.Coefficient(), p.Scale()+2), RoundHalfAwayFromZero).withoutTrailingZeros()
	}
	return decimalFromFloatShortest(a.Float()*percent/100, 64)
}

// exactDecimalFromFloat returns the shortest decimal representation of f,
// the literal that parses back to f, as exact DecimalAmount, so 0.145 has the
// coefficient 145 and scale 3. It returns false if f is not finite or if its
// shortest representation needs more than MaxDecimalAmountScale decimal
// places or doesn't fit the coefficient range.
func exactDecimalFromFloat(f float64) (DecimalAmount, bool) {
	if coefficient, scale, ok := shortestDecimalFast(f); ok {
		return packDecimalAmount(coefficient, scale), true
	}
	return exactDecimalFromFloatFormatted(f)
}

// exactDecimalFromFloatFormatted is exactDecimalFromFloat without the
// float64 fast path, parsing the digits formatted by strconv.FormatFloat.
func exactDecimalFromFloatFormatted(f float64) (DecimalAmount, bool) {
	d, err := ParseDecimalAmount(strconv.FormatFloat(f, 'f', -1, 64))
	return d, err == nil && d.IsFinite()
}

// shortestDecimalFast returns the shortest decimal representation of f as
// coefficient and scale, the digits that strconv.FormatFloat(f, 'f', -1, 64)
// writes, and whether it could prove them with a few float64 operations,
// which is an order of magnitude faster than formatting and parsing them.
// It proves them for every f written with up to 15 significant digits
// and at most MaxDecimalAmountScale decimal places.
//
// A decimal k·10^-s with float64 integers k and 10^s parses back to f if the
// correctly rounded IEEE 754 division k/10^s equals f, because parsing rounds
// the same way. Such a k lies within the rounding interval of f scaled by
// 10^s, which is at most |f·10^s|·2^-52 wide, and the float64 f·10^s rounds
// by at most |f·10^s|·2^-53. Below 2^50 these are less than 1/4 and 1/8, so
// the interval holds one k at most, and that is math.Round of the float64
// f·10^s. The relative bounds hold because a nonzero k·10^-s with s up to
// MaxDecimalAmountScale never parses to a subnormal f.
// Below 2^50 no integer other than f itself parses to f, and all k·10^-s that
// do lie within a relative 2^-52 of f, so they share the position of their
// leading digit unless one of them is a power of ten, which then is the only
// one of the smallest scale. So the smallest scale has the fewest digits and
// its k is the one FormatFloat writes. A k below 2^50 is never a midpoint
// between two float64 values, which needs 54 significant bits, so this
// doesn't depend on how a shortest algorithm treats the ends of the rounding
// interval either.
func shortestDecimalFast(f float64) (coefficient int64, scale int, ok bool) {
	for scale = 0; scale <= MaxDecimalAmountScale; scale++ {
		pow10 := math.Pow10(scale) // exact up to 10^22
		scaled := f * pow10
		if !(math.Abs(scaled) < 1<<50) { // also NaN and ±Inf
			return 0, 0, false
		}
		if k := math.Round(scaled); k/pow10 == f {
			return int64(k), scale, true
		}
	}
	return 0, 0, false
}

// withoutTrailingZeros returns a with the trailing zero decimal places of its
// coefficient removed, which is the shortest representation of its value.
func (a DecimalAmount) withoutTrailingZeros() DecimalAmount {
	if !a.IsFinite() {
		return a
	}
	coeff, scale := a.Coefficient(), a.Scale()
	for scale > 0 && coeff%10 == 0 {
		coeff, scale = coeff/10, scale-1
	}
	return packDecimalAmount(coeff, scale)
}

// Mul returns the exact product a × b, computed in 128-bit integer arithmetic
// (no heap allocation). The result scale is a.Scale()+b.Scale(), reduced only
// when needed to keep the result representable: exact trailing zeros are
// stripped first and only then is the value rounded — once, with the given
// rounding mode — at the largest scale that still fits. Overflow of the
// integer part yields ±Inf; NaN propagates and ±Inf × 0 yields NaN.
func (a DecimalAmount) Mul(b DecimalAmount, rounding RoundingMode) DecimalAmount {
	if r, ok := mulNonFinite(a, b); ok {
		return r
	}
	ca, cb := a.Coefficient(), b.Coefficient()
	negative := (ca < 0) != (cb < 0)
	hi, lo := bits.Mul64(abs64(ca), abs64(cb))
	return decimalFitRound(hi, lo, a.Scale()+b.Scale(), negative, rounding)
}

// Div returns a / b, computed in 128-bit integer arithmetic (no heap
// allocation). A quotient that terminates within MaxDecimalAmountScale decimal
// places is returned exactly, with trailing zeros stripped down to (at least)
// the preferred scale a.Scale()-b.Scale(); a non-terminating quotient is
// rounded once with the given rounding mode at the largest scale whose
// coefficient is representable. Division by zero yields ±Inf (or NaN for 0/0),
// overflow of the integer part yields ±Inf, and NaN propagates.
func (a DecimalAmount) Div(b DecimalAmount, rounding RoundingMode) DecimalAmount {
	if r, ok := divNonFinite(a, b); ok {
		return r
	}
	ca, cb := a.Coefficient(), b.Coefficient()
	if cb == 0 {
		if ca == 0 {
			return DecimalAmountNaN()
		}
		return decimalInf(ca < 0)
	}
	negative := (ca < 0) != (cb < 0)
	preferred := max(a.Scale()-b.Scale(), 0)
	ua, ub := abs64(ca), abs64(cb)
	// Try scales from the maximum downwards; each candidate rounds the true
	// quotient exactly once. The coefficient at result scale s is
	// ca·10^(s+b.Scale()-a.Scale()) / cb; the exponent stays non-negative for
	// every s down to the preferred scale, where the quotient always fits.
	for scale := MaxDecimalAmountScale; scale >= 0; scale-- {
		hi, lo, fits := mulByPow10u128(ua, scale+b.Scale()-a.Scale())
		if !fits {
			continue // the quotient cannot fit either, retry one place lower
		}
		quoHi, quoLo, rem := div128by64(hi, lo, ub)
		exact := rem == 0
		if roundUpMagnitude(rounding, quoLo, rem, ub, negative) {
			quoLo++
			if quoLo == 0 {
				quoHi++
			}
		}
		if quoHi != 0 || quoLo > uint64(maxDecimalAmountCoefficient) {
			continue // does not fit, retry with one decimal place less
		}
		if exact {
			for scale > preferred && quoLo%10 == 0 {
				quoLo /= 10
				scale--
			}
		}
		coeff := int64(quoLo) //#nosec G115 -- quoLo is a bounded coefficient magnitude
		if negative {
			coeff = -coeff
		}
		return packDecimalAmount(coeff, scale)
	}
	// Even the integer part of the quotient overflows the coefficient range.
	return decimalInf(negative)
}

// mulByPow10u128 returns u·10^n as a 128-bit magnitude for n in
// [0, 2·MaxDecimalAmountScale]. fits is false when the product overflows
// 128 bits, which for coefficient-range inputs implies the quotient derived
// from it cannot fit the coefficient range either.
func mulByPow10u128(u uint64, n int) (hi, lo uint64, fits bool) {
	if n <= MaxDecimalAmountScale {
		hi, lo = bits.Mul64(u, pow10u(n))
		return hi, lo, true
	}
	hi, lo = bits.Mul64(u, pow10u(MaxDecimalAmountScale))
	m := pow10u(n - MaxDecimalAmountScale)
	hiHi, hiLo := bits.Mul64(hi, m)
	if hiHi != 0 {
		return 0, 0, false
	}
	carry, lo2 := bits.Mul64(lo, m)
	hi2, overflow := bits.Add64(hiLo, carry, 0)
	if overflow != 0 {
		return 0, 0, false
	}
	return hi2, lo2, true
}

// RoundToDecimals returns the amount rounded to the given number of decimal
// places with the given rounding mode. The result always has scale == decimals;
// increasing the scale pads with zeros. A non-finite amount is returned
// unchanged and padding overflow yields ±Inf. It panics if decimals is out of
// range [0, MaxDecimalAmountScale].
func (a DecimalAmount) RoundToDecimals(decimals int, rounding RoundingMode) DecimalAmount {
	if decimals < 0 || decimals > MaxDecimalAmountScale {
		panic(fmt.Sprintf("money.DecimalAmount.RoundToDecimals decimals %d out of range [0, %d]", decimals, MaxDecimalAmountScale))
	}
	if !a.IsFinite() {
		return a
	}
	coeff, over := scaleCoefficient(a.Coefficient(), a.Scale(), decimals, rounding)
	if over {
		return decimalInf(a.Signbit())
	}
	return packDecimalAmount(coeff, decimals)
}

// RoundToCents returns the amount rounded to 2 decimal places using the given
// rounding mode.
func (a DecimalAmount) RoundToCents(rounding RoundingMode) DecimalAmount {
	return a.RoundToDecimals(2, rounding)
}

// RoundToInt returns the amount rounded to an integer (scale 0) using the given
// rounding mode.
func (a DecimalAmount) RoundToInt(rounding RoundingMode) DecimalAmount {
	return a.RoundToDecimals(0, rounding)
}

// String returns the exact decimal representation of the amount using a dot as
// decimal separator and no thousands separator, with exactly Scale digits after
// the point. Non-finite values return "NaN", "Inf" or "-Inf".
// String implements fmt.Stringer.
func (a DecimalAmount) String() string {
	if !a.IsFinite() {
		return nonFiniteString(a)
	}
	intPart, fracPart, neg := a.parts()
	var b strings.Builder
	b.Grow(len(intPart) + len(fracPart) + 2)
	if neg {
		b.WriteByte('-')
	}
	b.WriteString(intPart)
	if fracPart != "" {
		b.WriteByte('.')
		b.WriteString(fracPart)
	}
	return b.String()
}

// nonFiniteString returns the token for a non-finite value. These tokens
// round-trip through ParseDecimalAmount.
func nonFiniteString(a DecimalAmount) string {
	switch {
	case a.IsNaN():
		return "NaN"
	case a.Signbit():
		return "-Inf"
	default:
		return "Inf"
	}
}

// GoString returns a Go source representation of the amount for debugging.
// GoString implements fmt.GoStringer.
func (a DecimalAmount) GoString() string {
	switch {
	case a.IsNaN():
		return "money.DecimalAmountNaN()"
	case a.IsInf(1):
		return "money.DecimalAmountInf(1)"
	case a.IsInf(-1):
		return "money.DecimalAmountInf(-1)"
	default:
		return fmt.Sprintf("money.NewDecimalAmount(%d, %d)", a.Coefficient(), a.Scale())
	}
}

// FormatSep returns the exact decimal representation of the amount with the
// given decimal separator and optional thousands separator grouping the integer
// part. A zero thousandsSep disables grouping; a zero decimalSep defaults to
// '.'. The number of fractional digits is the amount's Scale.
func (a DecimalAmount) FormatSep(thousandsSep, decimalSep rune) string {
	if !a.IsFinite() {
		return nonFiniteString(a)
	}
	if decimalSep == 0 {
		decimalSep = '.'
	}
	intPart, fracPart, neg := a.parts()
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	writeGrouped(&b, intPart, thousandsSep)
	if fracPart != "" {
		b.WriteRune(decimalSep)
		b.WriteString(fracPart)
	}
	return b.String()
}

// Format implements fmt.Formatter, giving the amount format-string aware output:
//
//	%s, %v  exact decimal string (like String)
//	%#v     Go source representation (like GoString)
//	%q      double-quoted exact decimal string
//	%f, %F  fixed-point with the precision as decimal places
//	        (default: the amount's own Scale)
//	%d      integer part, rounded to zero decimals
//
// The '+' and ' ' flags control the sign of positive values, the '#' flag
// groups the integer part with ',' thousands separators (for %s, %q, %f, %F,
// and %d; %#v prints GoString), and the width with the '-' and '0' flags
// controls padding. Formatting never panics.
//
// For %v the '+' flag is ignored because %+v means "add field names" in fmt,
// which passes the flag on to the fields of a struct, so a struct with a
// DecimalAmount field prints as {T:1234.50} like a struct with an int field.
func (a DecimalAmount) Format(f fmt.State, verb rune) {
	if verb == 'v' {
		f = withoutPlusFlag{f}
	}
	if !a.IsFinite() {
		if verb == 'v' && f.Flag('#') {
			writeStr(f, a.GoString())
			return
		}
		s := a.String() // "NaN", "Inf" or "-Inf"
		if a.IsInf(1) {
			if f.Flag('+') {
				s = "+" + s
			} else if f.Flag(' ') {
				s = " " + s
			}
		}
		if verb == 'q' {
			s = strconv.Quote(s)
		}
		// Non-finite tokens are never zero-padded, matching the standard
		// library (e.g. "%08.2f" of +Inf is "     Inf", not "00000Inf").
		writeSpacePadded(f, s)
		return
	}
	switch verb {
	case 'v':
		if f.Flag('#') {
			writeStr(f, a.GoString())
			return
		}
		writePadded(f, a.formatBody(f, a.Scale()))
	case 's':
		writePadded(f, a.formatBody(f, a.Scale()))
	case 'q':
		writePadded(f, strconv.Quote(a.formatBody(f, a.Scale())))
	case 'f', 'F':
		prec := a.Scale()
		if p, ok := f.Precision(); ok {
			prec = min(p, MaxDecimalAmountScale)
		}
		writePadded(f, a.formatBody(f, prec))
	case 'd':
		writePadded(f, a.formatBody(f, 0))
	default:
		fmt.Fprintf(f, "%%!%c(money.DecimalAmount=%s)", verb, a.String())
	}
}

// withoutPlusFlag is a fmt.State that hides the '+' flag,
// which DecimalAmount.Format ignores for the %v verb.
type withoutPlusFlag struct{ fmt.State }

func (s withoutPlusFlag) Flag(c int) bool {
	return c != '+' && s.State.Flag(c)
}

// MarshalJSON implements json.Marshaler, encoding a finite amount as an unquoted
// JSON number that preserves the exact value and scale, e.g. 1234.56. Non-finite
// values are encoded as the quoted strings "NaN", "Inf" or "-Inf" (JSON has no
// number literal for them). UnmarshalJSON accepts a quoted string for any value.
func (a DecimalAmount) MarshalJSON() ([]byte, error) {
	if !a.IsFinite() {
		return []byte(strconv.Quote(a.String())), nil
	}
	return []byte(a.String()), nil
}

// UnmarshalJSON implements json.Unmarshaler and accepts a JSON number, a quoted
// decimal string, or null. null and "" are decoded as zero.
//
// A JSON number is parsed exactly from its digits, including the exponent form
// ("1.5e2") that encoders emit for float64 values outside 1e-6..1e21. A quoted
// string is first decoded as a Go string so escape sequences are resolved, then
// parsed with ParseDecimalAmount, which also accepts the non-finite tokens and
// locale-specific separators.
//
// Every value produced by MarshalJSON decodes back to the identical
// coefficient and scale.
func (a *DecimalAmount) UnmarshalJSON(data []byte) error {
	s := string(data)
	if s == "null" {
		*a = DecimalAmount{}
		return nil
	}
	// Decode a JSON string through the standard library so \uXXXX and other
	// escape sequences are resolved, not just the surrounding quotes stripped.
	if len(s) > 0 && s[0] == '"' {
		if err := json.Unmarshal(data, &s); err != nil {
			return fmt.Errorf("can't unmarshal JSON %s as money.DecimalAmount: %w", data, err)
		}
	}
	if s == "" {
		*a = DecimalAmount{}
		return nil
	}
	parsed, err := ParseDecimalAmount(s)
	if err != nil {
		return fmt.Errorf("can't unmarshal JSON %s as money.DecimalAmount: %w", data, err)
	}
	*a = parsed
	return nil
}

// MarshalText implements encoding.TextMarshaler, returning the exact decimal
// string (like String).
func (a DecimalAmount) MarshalText() ([]byte, error) {
	return []byte(a.String()), nil
}

// MarshalXMLAttr implements encoding/xml.MarshalerAttr by writing the
// text of MarshalText, and no attribute for a nil pointer, because
// encoding/xml calls MarshalText through a nil pointer attribute field
// and panics.
func (a *DecimalAmount) MarshalXMLAttr(name xml.Name) (xml.Attr, error) {
	return internal.MarshalXMLAttrText(a, name)
}

// UnmarshalText implements encoding.TextUnmarshaler. An empty text is decoded
// as zero.
func (a *DecimalAmount) UnmarshalText(text []byte) error {
	if len(text) == 0 {
		*a = DecimalAmount{}
		return nil
	}
	parsed, err := ParseDecimalAmount(string(text))
	if err != nil {
		return err
	}
	*a = parsed
	return nil
}

// MarshalBinary implements encoding.BinaryMarshaler, encoding the packed int64
// as 8 big-endian bytes.
func (a DecimalAmount) MarshalBinary() ([]byte, error) {
	buf := make([]byte, 8)
	binary.BigEndian.PutUint64(buf, uint64(a.packed)) //#nosec G115 -- packed is a bit pattern
	return buf, nil
}

// UnmarshalBinary implements encoding.BinaryUnmarshaler, decoding 8 big-endian
// bytes produced by MarshalBinary.
func (a *DecimalAmount) UnmarshalBinary(data []byte) error {
	if len(data) != 8 {
		return fmt.Errorf("money.DecimalAmount.UnmarshalBinary needs 8 bytes but got %d", len(data))
	}
	packed := int64(binary.BigEndian.Uint64(data)) //#nosec G115 -- restoring a bit pattern
	scale := int(packed & scaleMask)
	coeff := packed >> scaleBits
	switch {
	case scale == nonFiniteScale:
		// Canonicalize the non-finite encoding from its coefficient sign.
		switch {
		case coeff > 0:
			*a = decimalInf(false)
		case coeff < 0:
			*a = decimalInf(true)
		default:
			*a = DecimalAmountNaN()
		}
	case scale > MaxDecimalAmountScale:
		return fmt.Errorf("money.DecimalAmount.UnmarshalBinary got invalid scale %d", scale)
	case coeff < minDecimalAmountCoefficient || coeff > maxDecimalAmountCoefficient:
		return fmt.Errorf("money.DecimalAmount.UnmarshalBinary got out-of-range coefficient %d", coeff)
	default:
		a.packed = packed
	}
	return nil
}

// Value implements the database/sql/driver.Valuer interface, returning the
// exact decimal string.
//
// A string is the most widely compatible driver.Value for this type: the
// database receives the plain decimal literal and coerces it to whatever the
// target column is, so the same value works for numeric/decimal and for
// float8/real (and for text columns). Returning a float64 instead would cap the
// precision at ~17 significant digits and lose the scale, which defeats the
// point of an exact type on a numeric column; returning []byte risks being
// treated as bytea by some drivers.
//
// Non-finite values use the spellings "NaN", "Infinity" and "-Infinity", which
// both float8 and numeric accept as input (numeric accepts the infinities since
// PostgreSQL 14). Scan and ParseDecimalAmount read all of them back.
func (a DecimalAmount) Value() (driver.Value, error) {
	if !a.IsFinite() {
		switch {
		case a.IsNaN():
			return "NaN", nil
		case a.Signbit():
			return "-Infinity", nil
		default:
			return "Infinity", nil
		}
	}
	return a.String(), nil
}

// Scan implements the database/sql.Scanner interface, covering every numeric
// driver.Value a SQL driver can deliver:
//
//   - string and []byte, as returned for numeric/decimal columns, parsed
//     exactly with ParseDecimalAmount (including the "NaN"/"Infinity" literals
//     and the exponent form float8 uses in its text output)
//   - int64, as returned for integer columns
//   - float64, as returned for float8/real columns, converted via its shortest
//     exact decimal representation
//
// A float64 too large for the coefficient is rejected rather than silently
// saturated to ±Inf, matching the int64 case. Underflow is not symmetric: a
// float64 needing more than MaxDecimalAmountScale fractional digits is rounded
// to that scale, so a tiny nonzero value like 1e-300 scans as zero without an
// error. float8 carries no exact decimal that small, and rejecting it would
// make a column of near-zero rounding noise unreadable.
func (a *DecimalAmount) Scan(value any) error {
	switch x := value.(type) {
	case string:
		return a.scanParse(x)
	case []byte:
		return a.scanParse(string(x))
	case int64:
		if x < minDecimalAmountCoefficient || x > maxDecimalAmountCoefficient {
			return fmt.Errorf("int64 %d is out of range for money.DecimalAmount", x)
		}
		*a = packDecimalAmount(x, 0)
		return nil
	case float64:
		scanned := decimalFromFloatShortest(x, 64)
		// decimalFromFloatShortest reports overflow as ±Inf, but a finite column
		// value must not silently turn into infinity.
		if !scanned.IsFinite() && !math.IsInf(x, 0) && !math.IsNaN(x) {
			return fmt.Errorf("float64 %v is out of range for money.DecimalAmount", x)
		}
		*a = scanned
		return nil
	default:
		return fmt.Errorf("can't scan value of type %T as money.DecimalAmount", value)
	}
}

// ScanString implements the strfmt scanning convention by parsing source as a
// DecimalAmount. If validate is true, a non-finite result (NaN or ±Inf) is
// rejected, mirroring Amount.ScanString.
func (a *DecimalAmount) ScanString(source string, validate bool) error {
	parsed, err := ParseDecimalAmount(source)
	if err != nil {
		return err
	}
	if validate && !parsed.Valid() {
		return fmt.Errorf("invalid money.DecimalAmount: %q", source)
	}
	*a = parsed
	return nil
}

// JSONSchema returns the JSON Schema for a DecimalAmount as either a number
// (finite values) or a string ("NaN", "Inf", "-Inf"), matching MarshalJSON.
func (DecimalAmount) JSONSchema() *jsonschema.Schema {
	// Finite values marshal as a JSON number; non-finite values marshal as the
	// quoted strings "NaN", "Inf" or "-Inf", so the schema allows either.
	return &jsonschema.Schema{
		Title:       "Decimal Amount",
		Description: `Exact fixed-point monetary amount; a JSON number, or "NaN"/"Inf"/"-Inf" for non-finite values`,
		OneOf: []*jsonschema.Schema{
			{Type: "number"},
			{Type: "string"},
		},
	}
}

func (a *DecimalAmount) scanParse(s string) error {
	parsed, err := ParseDecimalAmount(s)
	if err != nil {
		return err
	}
	*a = parsed
	return nil
}

// parts splits the absolute value into its integer and fractional digit strings
// (fracPart has exactly Scale digits, or is empty when Scale is 0) and reports
// whether the amount is negative.
func (a DecimalAmount) parts() (intPart, fracPart string, neg bool) {
	return decimalDigits(a.Coefficient(), a.Scale())
}

// formatBody renders the amount to prec decimal places (rounding half away from
// zero, padding with zeros when prec exceeds the scale) and applies the sign
// ('+'/' ') and grouping ('#') flags of f, but not width/padding. It never
// panics: reducing precision cannot overflow and padding is done with string
// zeros rather than by rescaling the coefficient.
func (a DecimalAmount) formatBody(f fmt.State, prec int) string {
	var intPart, fracPart string
	var neg bool
	if scale := a.Scale(); prec >= scale {
		intPart, fracPart, neg = a.parts()
		if pad := prec - scale; pad > 0 {
			fracPart += strings.Repeat("0", pad)
		}
	} else {
		// Display rounding uses half away from zero; a format verb cannot carry
		// a RoundingMode. Reducing precision never overflows.
		coeff, _ := scaleCoefficient(a.Coefficient(), scale, prec, RoundHalfAwayFromZero)
		intPart, fracPart, neg = decimalDigits(coeff, prec)
	}

	var b strings.Builder
	switch {
	case neg:
		b.WriteByte('-')
	case f.Flag('+'):
		b.WriteByte('+')
	case f.Flag(' '):
		b.WriteByte(' ')
	}
	if f.Flag('#') {
		writeGrouped(&b, intPart, ',')
	} else {
		b.WriteString(intPart)
	}
	if fracPart != "" {
		b.WriteByte('.')
		b.WriteString(fracPart)
	}
	return b.String()
}

// decimalFromFloatShortest converts f to the DecimalAmount given exactly by
// the shortest decimal representation that round-trips to f at the given
// bitSize (32 or 64), so no float precision is lost. A value whose shortest
// representation needs more than MaxDecimalAmountScale fractional digits (or
// does not fit the coefficient range) is instead converted at
// MaxDecimalAmountScale, rounding half away from zero (or yielding ±Inf on
// overflow). NaN and ±Inf map to the corresponding non-finite values.
func decimalFromFloatShortest(f float64, bitSize int) DecimalAmount {
	if parsed, err := ParseDecimalAmount(strconv.FormatFloat(f, 'f', -1, bitSize)); err == nil {
		return parsed
	}
	return decimalFromFloatRounded(f, bitSize, MaxDecimalAmountScale, RoundHalfAwayFromZero)
}

// decimalFromFloatRounded converts f to a DecimalAmount at the given scale by
// rounding the shortest decimal representation of f at the given bitSize
// (32 or 64) with the given rounding mode. The shortest decimal is the literal
// that parses back to f, so Amount(0.145) rounds to the 0.15 of its literal
// and not to the 0.14 of its binary value 0.14499999999999999001.
// A NaN or infinite f maps to the corresponding non-finite DecimalAmount and an
// out-of-range value maps to ±Inf. It panics only for an out-of-range scale
// (a programmer error).
func decimalFromFloatRounded(f float64, bitSize, scale int, rounding RoundingMode) DecimalAmount {
	if scale < 0 || scale > MaxDecimalAmountScale {
		panic(fmt.Sprintf("money.DecimalAmount from float %v: scale %d out of range [0, %d]", f, scale, MaxDecimalAmountScale))
	}
	switch {
	case math.IsNaN(f):
		return DecimalAmountNaN()
	case math.IsInf(f, 0):
		return decimalInf(math.Signbit(f))
	}
	negative := math.Signbit(f)
	intDigits, fracDigits, _ := strings.Cut(strconv.FormatFloat(math.Abs(f), 'f', -1, bitSize), ".")
	digits := strings.TrimLeft(roundDecimalDigits(intDigits, fracDigits, scale, negative, rounding), "0")
	var coeff int64
	if digits != "" {
		var err error
		// The digits have no sign, so ParseInt only fails for too many of them
		// and parsing them as signed needs no unsigned to signed conversion
		coeff, err = strconv.ParseInt(digits, 10, 64)
		if err != nil || coeff > maxDecimalAmountCoefficient {
			return decimalInf(negative)
		}
	}
	if negative {
		coeff = -coeff
	}
	return packDecimalAmount(coeff, scale)
}

// roundDecimalDigits rounds the non-negative decimal number with the integer
// digits intDigits and the fractional digits fracDigits to the given number of
// decimal places with the rounding mode, where negative decimals round to tens,
// hundreds, and so on. negative is the sign of the number for the rounding
// modes that depend on it. It returns the digits of the rounded number times
// 10^decimals, which may have leading zeros and are empty for zero.
// Rounding the digits instead of a binary float keeps ties like 0.145 exact.
func roundDecimalDigits(intDigits, fracDigits string, decimals int, negative bool, rounding RoundingMode) string {
	digits := intDigits + fracDigits
	keep := len(intDigits) + decimals // number of leading digits to keep
	if keep >= len(digits) {
		return digits + strings.Repeat("0", keep-len(digits))
	}
	kept, cut := "", "0"+digits // every digit is cut, after -keep zeros if keep < 0
	switch {
	case keep == 0:
		cut = digits
	case keep > 0:
		kept, cut = digits[:keep], digits[keep:]
	}
	halfCmp, nonZero := compareCutFractionToHalf(cut)
	odd := kept != "" && (kept[len(kept)-1]-'0')%2 == 1
	if !nonZero || !roundAwayFromZero(rounding, negative, odd, halfCmp) {
		return kept
	}
	// Add one to the last kept digit, carrying over nines
	b := []byte(kept)
	i := len(b) - 1
	for ; i >= 0 && b[i] == '9'; i-- {
		b[i] = '0'
	}
	if i < 0 {
		return "1" + string(b)
	}
	b[i]++
	return string(b)
}

// decimalDigits splits abs(coeff) into integer and fractional digit strings for
// the given scale and reports whether coeff is negative.
func decimalDigits(coeff int64, scale int) (intPart, fracPart string, neg bool) {
	neg = coeff < 0
	if neg {
		coeff = -coeff
	}
	digits := strconv.FormatInt(coeff, 10)
	switch {
	case scale == 0:
		return digits, "", neg
	case len(digits) <= scale:
		return "0", strings.Repeat("0", scale-len(digits)) + digits, neg
	default:
		return digits[:len(digits)-scale], digits[len(digits)-scale:], neg
	}
}

// writeGrouped writes the ASCII digit string intPart to b, inserting sep between
// every group of three digits from the right. A zero sep disables grouping.
func writeGrouped(b *strings.Builder, intPart string, sep rune) {
	if sep == 0 {
		b.WriteString(intPart)
		return
	}
	n := len(intPart)
	for i := range n {
		if i > 0 && (n-i)%3 == 0 {
			b.WriteRune(sep)
		}
		b.WriteByte(intPart[i])
	}
}

// writeSpacePadded writes s to f padded with spaces to the field width,
// honoring the '-' (left-align) flag but never the '0' flag. Used for
// non-finite tokens, which the standard library never zero-pads.
func writeSpacePadded(f fmt.State, s string) {
	width, ok := f.Width()
	if !ok || len(s) >= width {
		writeStr(f, s)
		return
	}
	pad := strings.Repeat(" ", width-len(s))
	if f.Flag('-') {
		writeStr(f, s+pad)
	} else {
		writeStr(f, pad+s)
	}
}

// writePadded writes s to f, applying the width and the '-' and '0' padding
// flags. s is expected to be ASCII (digits, sign, '.', ',', '"').
func writePadded(f fmt.State, s string) {
	width, ok := f.Width()
	if !ok || len(s) >= width {
		writeStr(f, s)
		return
	}
	pad := strings.Repeat(padByte(f), width-len(s))
	switch {
	case f.Flag('-'):
		writeStr(f, s)
		writeStr(f, pad)
	case f.Flag('0') && len(s) > 0 && (s[0] == '-' || s[0] == '+' || s[0] == ' '):
		// Zero-pad after the sign so it stays leftmost.
		writeStr(f, s[:1])
		writeStr(f, pad)
		writeStr(f, s[1:])
	default:
		writeStr(f, pad)
		writeStr(f, s)
	}
}

func padByte(f fmt.State) string {
	if f.Flag('0') && !f.Flag('-') {
		return "0"
	}
	return " "
}

// mulOverflow multiplies a and b and reports overflow. The first argument must
// be a value within the representable coefficient range so that the division
// check can never hit the MinInt64/-1 division trap.
func mulOverflow(a, b int64) (int64, bool) {
	if b == 0 {
		return 0, false
	}
	p := a * b
	if p/b != a {
		return 0, true
	}
	return p, false
}

// pow10u returns 10^scale as a uint64 for 0 ≤ scale ≤ MaxDecimalAmountScale.
func pow10u(scale int) uint64 {
	return uint64(decimalPow10[scale]) //#nosec G115 -- 10^scale is a positive int64
}

// writeStr writes s to the fmt.State f, discarding the write error, which a
// fmt.State never produces meaningfully.
func writeStr(f fmt.State, s string) {
	_, _ = io.WriteString(f, s) //#nosec G104 -- writing to a fmt.State cannot fail meaningfully
}

// abs64 returns the magnitude of x as an unsigned integer. It is correct for
// every int64 including math.MinInt64, whose negation wraps to itself and
// converts to the right magnitude 2^63.
func abs64(x int64) uint64 {
	if x < 0 {
		return uint64(-x)
	}
	return uint64(x)
}

// signOf returns -1, 0 or +1 for the sign of x.
func signOf(x int64) int {
	switch {
	case x < 0:
		return -1
	case x > 0:
		return +1
	default:
		return 0
	}
}

// addU128 returns the 128-bit sum of (h1,l1) and (h2,l2). The final carry is
// dropped: callers only add aligned coefficient magnitudes (< 2^119).
func addU128(h1, l1, h2, l2 uint64) (hi, lo uint64) {
	lo, carry := bits.Add64(l1, l2, 0)
	hi, _ = bits.Add64(h1, h2, carry)
	return hi, lo
}

// subU128 returns (h1,l1) - (h2,l2). The caller must ensure the first operand is
// the larger magnitude so the result does not borrow past 128 bits.
func subU128(h1, l1, h2, l2 uint64) (hi, lo uint64) {
	lo, borrow := bits.Sub64(l1, l2, 0)
	hi, _ = bits.Sub64(h1, h2, borrow)
	return hi, lo
}

// cmpUint128 compares two 128-bit unsigned values (hi, lo), returning -1, 0 or +1.
func cmpUint128(aHi, aLo, bHi, bLo uint64) int {
	switch {
	case aHi < bHi:
		return -1
	case aHi > bHi:
		return +1
	case aLo < bLo:
		return -1
	case aLo > bLo:
		return +1
	default:
		return 0
	}
}

// decimalFitRound packs the exact 128-bit magnitude (hi, lo) at scale,
// reducing the scale only as needed to make the value representable: exact
// trailing zeros are stripped first, and a value that still needs more
// precision than representable is rounded — once, against the original
// magnitude — with the given rounding mode at the largest scale that fits.
// ±Inf is returned only when the integer part overflows.
func decimalFitRound(hi, lo uint64, scale int, negative bool, rounding RoundingMode) DecimalAmount {
	// Strip exact trailing zeros while the value does not fit.
	for scale > 0 && (scale > MaxDecimalAmountScale || hi != 0 || lo > uint64(maxDecimalAmountCoefficient)) {
		quoHi, quoLo, rem := div128by64(hi, lo, 10)
		if rem != 0 {
			break
		}
		hi, lo, scale = quoHi, quoLo, scale-1
	}
	if scale <= MaxDecimalAmountScale && hi == 0 && lo <= uint64(maxDecimalAmountCoefficient) {
		coeff := int64(lo) //#nosec G115 -- lo is a bounded coefficient magnitude
		if negative {
			coeff = -coeff
		}
		return packDecimalAmount(coeff, scale)
	}
	// Rounded reduction: divide the remaining magnitude by 10^drop for the
	// smallest drop that fits, so the value is rounded exactly once.
	for drop := max(1, scale-MaxDecimalAmountScale); drop <= scale && drop <= MaxDecimalAmountScale; drop++ {
		divisor := pow10u(drop)
		quoHi, quoLo, rem := div128by64(hi, lo, divisor)
		if roundUpMagnitude(rounding, quoLo, rem, divisor, negative) {
			quoLo++
			if quoLo == 0 {
				quoHi++
			}
		}
		if quoHi == 0 && quoLo <= uint64(maxDecimalAmountCoefficient) {
			coeff := int64(quoLo) //#nosec G115 -- quoLo is a bounded coefficient magnitude
			if negative {
				coeff = -coeff
			}
			return packDecimalAmount(coeff, scale-drop)
		}
	}
	return decimalInf(negative)
}

// addNonFinite applies the non-finite rules of Add/Sub. It returns (result,
// true) when at least one operand is non-finite, otherwise (_, false).
func addNonFinite(a, b DecimalAmount) (DecimalAmount, bool) {
	if a.IsFinite() && b.IsFinite() {
		return DecimalAmount{}, false
	}
	if a.IsNaN() || b.IsNaN() {
		return DecimalAmountNaN(), true
	}
	// At least one is ±Inf, neither is NaN.
	if !a.IsFinite() && !b.IsFinite() {
		if a.Signbit() != b.Signbit() {
			return DecimalAmountNaN(), true // +Inf + -Inf
		}
		return a, true
	}
	if !a.IsFinite() {
		return a, true
	}
	return b, true
}

// mulNonFinite applies the non-finite rules of Mul.
func mulNonFinite(a, b DecimalAmount) (DecimalAmount, bool) {
	if a.IsFinite() && b.IsFinite() {
		return DecimalAmount{}, false
	}
	if a.IsNaN() || b.IsNaN() {
		return DecimalAmountNaN(), true
	}
	if a.IsZero() || b.IsZero() { // ±Inf × 0
		return DecimalAmountNaN(), true
	}
	return decimalInf(a.Signbit() != b.Signbit()), true
}

// divNonFinite applies the non-finite rules of Div. Division by a finite zero is
// left to the finite path.
func divNonFinite(a, b DecimalAmount) (DecimalAmount, bool) {
	if a.IsFinite() && b.IsFinite() {
		return DecimalAmount{}, false
	}
	if a.IsNaN() || b.IsNaN() {
		return DecimalAmountNaN(), true
	}
	if !a.IsFinite() && !b.IsFinite() {
		return DecimalAmountNaN(), true // Inf / Inf
	}
	if !a.IsFinite() { // Inf / finite
		return decimalInf(a.Signbit() != b.Signbit()), true
	}
	// finite / Inf = 0 at the receiver's scale.
	return packDecimalAmount(0, a.Scale()), true
}

// div128by64 divides the 128-bit unsigned value (hi, lo) by d (which must be
// non-zero), returning the 128-bit quotient (quoHi, quoLo) and the 64-bit
// remainder.
func div128by64(hi, lo, d uint64) (quoHi, quoLo, rem uint64) {
	if hi >= d {
		quoHi, hi = bits.Div64(0, hi, d) // hi/d and hi%d; safe because 0 < d
	}
	quoLo, rem = bits.Div64(hi, lo, d) // hi < d now, so no quotient overflow
	return quoHi, quoLo, rem
}

// decimalDigitsOf returns the sequence of all digit runes of str.
// float.ParseDetails only accepts digits, sign, separators and the exponent
// runes 'eE', and separators carry no digits, so for a string it accepted the
// digits alone reconstruct the number's significand.
func decimalDigitsOf(str string) string {
	var b strings.Builder
	b.Grow(len(str))
	for _, r := range str {
		if r >= '0' && r <= '9' {
			b.WriteByte(byte(r))
		}
	}
	return b.String()
}

// roundUpMagnitude reports whether the truncated quotient magnitude quo (with
// remainder rem over divisor d and the given sign) should be incremented by one
// under the rounding mode. rem must be less than d.
func roundUpMagnitude(mode RoundingMode, quo, rem, d uint64, negative bool) bool {
	if rem == 0 {
		return false
	}
	// Compare 2·rem to d to locate rem relative to the halfway point.
	// rem < d ≤ 10^18 < 2^60, so doubling cannot overflow.
	var halfCmp int
	switch double := rem * 2; {
	case double > d:
		halfCmp = +1
	case double < d:
		halfCmp = -1
	}
	return roundAwayFromZero(mode, negative, quo&1 == 1, halfCmp)
}

// roundAwayFromZero is the shared rounding decision for a value truncated toward
// zero that has a non-zero remainder. quotientOdd is the parity of the truncated
// magnitude and halfCmp compares the remainder to the halfway point
// (-1 below, 0 exactly half, +1 above). It reports whether the magnitude should
// be incremented (i.e. rounded away from zero).
func roundAwayFromZero(mode RoundingMode, negative, quotientOdd bool, halfCmp int) bool {
	switch mode {
	case RoundDown:
		return false
	case RoundUp:
		return true
	case RoundFloor:
		return negative // toward -Inf: away from zero only when negative
	case RoundCeil:
		return !negative // toward +Inf: away from zero only when positive
	}
	// Ties-to-nearest variants.
	if halfCmp > 0 {
		return true
	}
	if halfCmp < 0 {
		return false
	}
	switch mode {
	case RoundHalfToEven:
		return quotientOdd
	case RoundHalfUp:
		return !negative
	case RoundHalfDown:
		return negative
	default: // RoundHalfAwayFromZero
		return true
	}
}

// scaleCoefficient returns coeff represented at toScale instead of fromScale and
// reports overflow. Increasing the scale multiplies by a power of ten and
// overflows when the coefficient no longer fits the representable range;
// decreasing the scale rounds according to rounding and never overflows.
func scaleCoefficient(coeff int64, fromScale, toScale int, rounding RoundingMode) (int64, bool) {
	switch {
	case toScale == fromScale:
		return coeff, false
	case toScale > fromScale:
		product, over := mulOverflow(coeff, decimalPow10[toScale-fromScale])
		if over || product < minDecimalAmountCoefficient || product > maxDecimalAmountCoefficient {
			return 0, true
		}
		return product, false
	default:
		negative := coeff < 0
		u := abs64(coeff)
		d := pow10u(fromScale - toScale)
		q := u / d
		if roundUpMagnitude(rounding, q, u%d, d, negative) {
			q++
		}
		// q is a bounded coefficient magnitude ≤ maxDecimalAmountCoefficient.
		if negative {
			return -int64(q), false //#nosec G115 -- q is a bounded coefficient magnitude
		}
		return int64(q), false //#nosec G115 -- q is a bounded coefficient magnitude
	}
}
