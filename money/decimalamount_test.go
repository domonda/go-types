package money

import (
	"bytes"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"strconv"
	"testing"

	"github.com/domonda/go-types/internal/xmlattrtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDecimalAmount_packing(t *testing.T) {
	cases := []struct {
		coeff int64
		scale int
	}{
		{0, 0},
		{123456, 2},
		{-123456, 2},
		{1, 18},
		{-1, 18},
		{maxDecimalAmountCoefficient, 0},
		{minDecimalAmountCoefficient, 0},
		{maxDecimalAmountCoefficient, 18},
		{minDecimalAmountCoefficient, 18},
	}
	for _, c := range cases {
		a := NewDecimalAmount(c.coeff, c.scale)
		assert.Equal(t, c.coeff, a.Coefficient(), "coefficient for %d/%d", c.coeff, c.scale)
		assert.Equal(t, c.scale, a.Scale(), "scale for %d/%d", c.coeff, c.scale)
	}
}

func TestDecimalAmount_zeroValue(t *testing.T) {
	var a DecimalAmount
	assert.Equal(t, int64(0), a.Coefficient())
	assert.Equal(t, 0, a.Scale())
	assert.True(t, a.IsZero())
	assert.Equal(t, "0", a.String())
}

func TestNewDecimalAmount_panics(t *testing.T) {
	assert.Panics(t, func() { NewDecimalAmount(1, -1) })
	assert.Panics(t, func() { NewDecimalAmount(1, MaxDecimalAmountScale+1) })
	assert.Panics(t, func() { NewDecimalAmount(maxDecimalAmountCoefficient+1, 0) })
	assert.Panics(t, func() { NewDecimalAmount(minDecimalAmountCoefficient-1, 0) })
}

func TestParseDecimalAmount(t *testing.T) {
	cases := []struct {
		str   string
		coeff int64
		scale int
	}{
		{"0", 0, 0},
		{"1234", 1234, 0},
		{"1234.56", 123456, 2},
		{"-99.99", -9999, 2},
		{"0.005", 5, 3},
		{"-0.005", -5, 3},
		{"007.50", 750, 2},
		{"1,234.56", 123456, 2}, // English grouping
		{"1.234,56", 123456, 2}, // German grouping
		{"1'234.56", 123456, 2}, // Swiss grouping
		{"1,234,567.89", 123456789, 2},
		{"-0.00", 0, 2},
		// Exactness: this loses its last cent through a float64 round-trip
		// but must be preserved here.
		{"99999999999999.99", 9999999999999999, 2},
	}
	for _, c := range cases {
		a, err := ParseDecimalAmount(c.str)
		require.NoError(t, err, "ParseDecimalAmount(%q)", c.str)
		assert.Equal(t, c.coeff, a.Coefficient(), "coefficient of %q", c.str)
		assert.Equal(t, c.scale, a.Scale(), "scale of %q", c.str)
	}

	type customString string
	a, err := ParseDecimalAmount(customString(" 12.34 "), 2)
	require.NoError(t, err)
	assert.Equal(t, "12.34", a.String())
	inf, err := ParseDecimalAmount(customString("Infinity"))
	require.NoError(t, err)
	assert.True(t, inf.IsInf(1))
}

func TestParseDecimalAmount_exactBeatsFloat(t *testing.T) {
	const s = "99999999999999.99"
	a, err := ParseDecimalAmount(s)
	require.NoError(t, err)
	assert.Equal(t, s, a.String())

	// The float64 path used by the plain Amount type loses the last cent.
	f, err := ParseAmount(s)
	require.NoError(t, err)
	assert.NotEqual(t, s, f.String())
}

// TestParseDecimalAmount_loneSeparator pins the documented asymmetry of a
// single separator: a lone '.' or ',' is the decimal separator, while the
// Swiss apostrophe and the French space only ever group thousands, so a
// Swiss "1'000" is a thousand and not one, and an apostrophe that can't
// group thousands is rejected instead of being read as a decimal separator.
func TestParseDecimalAmount_loneSeparator(t *testing.T) {
	cases := []struct {
		str   string
		coeff int64
		scale int
	}{
		{"1,000", 1000, 3},
		{"1.000", 1000, 3},
		{"1'000", 1000, 0},
		{"1 000", 1000, 0},
		{"-12'345", -12345, 0},
	}
	for _, c := range cases {
		a, err := ParseDecimalAmount(c.str)
		require.NoError(t, err, "ParseDecimalAmount(%q)", c.str)
		assert.Equal(t, c.coeff, a.Coefficient(), "coefficient of %q", c.str)
		assert.Equal(t, c.scale, a.Scale(), "scale of %q", c.str)
	}
	for _, s := range []string{"1'5", "1 5", "1'50", "1'0000"} {
		_, err := ParseDecimalAmount(s)
		assert.Error(t, err, "ParseDecimalAmount(%q)", s)
		_, err = ParseAmount(s)
		assert.Error(t, err, "ParseAmount(%q)", s)
	}
	amount, err := ParseAmount("1'000")
	require.NoError(t, err)
	assert.Equal(t, Amount(1000), amount, "ParseAmount agrees with ParseDecimalAmount")
}

func TestParseDecimalAmount_acceptedDecimals(t *testing.T) {
	_, err := ParseDecimalAmount("1.234", 0, 2)
	assert.Error(t, err, "3 decimals not in {0,2}")

	a, err := ParseDecimalAmount("1.23", 0, 2)
	require.NoError(t, err)
	assert.Equal(t, "1.23", a.String())
}

func TestParseDecimalAmount_errors(t *testing.T) {
	for _, s := range []string{
		"",
		"1.1234567890123456789", // 19 decimals > MaxDecimalAmountScale
		"999999999999999999",    // 18 nines ~1e18 exceeds coefficient range
		"abc",
		"1e-19",                   // exponent pushes the scale past MaxDecimalAmountScale
		"1e18",                    // exponent pushes the coefficient out of range
		"1e",                      // exponent marker without digits
		"1e999999999999999999999", // exponent too large for an int
	} {
		_, err := ParseDecimalAmount(s)
		assert.Error(t, err, "expected error parsing %q", s)
	}
}

// TestParseDecimalAmount_acceptedDecimalsRejectNonFinite protects that
// passing acceptedDecimals rejects NaN and ±Inf, as documented: the decimals
// of the result must be in the list, and a non-finite value has none. The
// allowlist is the guard of the caller for real money input, where a "NaN" or
// "Infinity" is never a valid amount. Without acceptedDecimals they are
// still parsed, because PostgreSQL numeric columns can hold them.
func TestParseDecimalAmount_acceptedDecimalsRejectNonFinite(t *testing.T) {
	for _, s := range []string{"NaN", "Inf", "+Inf", "-Inf", "Infinity", "+Infinity", "-Infinity", " Inf "} {
		a, err := ParseDecimalAmount(s, 2)
		assert.Error(t, err, "ParseDecimalAmount(%q, 2) = %v", s, a)

		a, err = ParseDecimalAmount(s)
		if assert.NoError(t, err, "ParseDecimalAmount(%q)", s) {
			assert.False(t, a.IsFinite(), "ParseDecimalAmount(%q)", s)
		}
	}
	a, err := ParseDecimalAmount("1,50", 0, 2)
	if assert.NoError(t, err) {
		assert.Equal(t, "1.50", a.String())
	}
}

// TestParseDecimalAmount_oneSign protects that an exact amount with a sign
// at both ends is an error instead of one of the signs winning: reading
// "+1.5-" as -1.5 or "-1+" as -1 books a misread value with a silently
// chosen sign. One leading or trailing sign stays valid.
func TestParseDecimalAmount_oneSign(t *testing.T) {
	for _, s := range []string{"+1.5-", "-1.5+", "-1+", "- 1.234,56 +", "+1+", "-1.5-"} {
		a, err := ParseDecimalAmount(s)
		assert.Error(t, err, "ParseDecimalAmount(%q) = %v", s, a)
	}
	for s, want := range map[string]string{"-1.5": "-1.5", "1.5-": "-1.5", "+1.5": "1.5", "1.5+": "1.5"} {
		a, err := ParseDecimalAmount(s)
		if assert.NoError(t, err, "ParseDecimalAmount(%q)", s) {
			assert.Equal(t, want, a.String(), "ParseDecimalAmount(%q)", s)
		}
	}
}

func TestParseDecimalAmount_nonFinite(t *testing.T) {
	for _, s := range []string{"NaN"} {
		a, err := ParseDecimalAmount(s)
		require.NoError(t, err)
		assert.True(t, a.IsNaN(), "%q should parse to NaN", s)
	}
	for _, s := range []string{"Inf", "+Inf"} {
		a, err := ParseDecimalAmount(s)
		require.NoError(t, err)
		assert.True(t, a.IsInf(1), "%q should parse to +Inf", s)
	}
	a, err := ParseDecimalAmount("-Inf")
	require.NoError(t, err)
	assert.True(t, a.IsInf(-1))
}

func TestDecimalAmount_String(t *testing.T) {
	cases := map[string]DecimalAmount{
		"0":        NewDecimalAmount(0, 0),
		"0.00":     NewDecimalAmount(0, 2),
		"1234.56":  NewDecimalAmount(123456, 2),
		"-1234.56": NewDecimalAmount(-123456, 2),
		"0.005":    NewDecimalAmount(5, 3),
		"-0.005":   NewDecimalAmount(-5, 3),
		"1.50":     NewDecimalAmount(150, 2),
		"1000":     NewDecimalAmount(1000, 0),
	}
	for want, a := range cases {
		assert.Equal(t, want, a.String(), "String of coeff=%d scale=%d", a.Coefficient(), a.Scale())
	}
}

func TestDecimalAmount_GoString(t *testing.T) {
	assert.Equal(t, "money.NewDecimalAmount(123456, 2)", NewDecimalAmount(123456, 2).GoString())
	assert.Equal(t, "money.NewDecimalAmount(123456, 2)", fmt.Sprintf("%#v", NewDecimalAmount(123456, 2)))
	// Non-finite sentinels produce constructor-call source (round-trips as Go).
	assert.Equal(t, "money.DecimalAmountNaN()", DecimalAmountNaN().GoString())
	assert.Equal(t, "money.DecimalAmountInf(-1)", DecimalAmountInf(-1).GoString())
}

func TestRoundingMode_String(t *testing.T) {
	// Every mode has a distinct name and an unknown mode is reported by value;
	// the strings match the constant identifiers so they are safe to log/parse.
	cases := map[RoundingMode]string{
		RoundHalfAwayFromZero: "RoundHalfAwayFromZero",
		RoundHalfToEven:       "RoundHalfToEven",
		RoundHalfUp:           "RoundHalfUp",
		RoundHalfDown:         "RoundHalfDown",
		RoundDown:             "RoundDown",
		RoundUp:               "RoundUp",
		RoundFloor:            "RoundFloor",
		RoundCeil:             "RoundCeil",
	}
	for mode, want := range cases {
		assert.Equal(t, want, mode.String())
	}
	assert.Equal(t, "Unknown rounding mode: 99", RoundingMode(99).String())
}

func TestDecimalAmount_FormatSep(t *testing.T) {
	a := NewDecimalAmount(123456789, 2) // 1234567.89
	assert.Equal(t, "1234567.89", a.FormatSep(0, '.'))
	assert.Equal(t, "1,234,567.89", a.FormatSep(',', '.'))
	assert.Equal(t, "1.234.567,89", a.FormatSep('.', ','))
	assert.Equal(t, "-1.234.567,89", a.Neg().FormatSep('.', ','))
	// zero decimalSep defaults to '.'
	assert.Equal(t, "1,234,567.89", a.FormatSep(',', 0))
}

func TestDecimalAmount_Format(t *testing.T) {
	a := NewDecimalAmount(123456, 2) // 1234.56
	cases := map[string]string{
		"%s":     "1234.56",
		"%v":     "1234.56",
		"%q":     `"1234.56"`,
		"%f":     "1234.56",   // default precision = scale
		"%.1f":   "1234.6",    // rounds half away from zero
		"%.4f":   "1234.5600", // pads
		"%.0f":   "1235",
		"%d":     "1235",
		"%#f":    "1,234.56", // grouping
		"%#d":    "1,235",
		"%+.2f":  "+1234.56",
		"% .2f":  " 1234.56",
		"%8.1f":  "  1234.6", // width padding
		"%-8.1f": "1234.6  ",
		"%08.1f": "001234.6",
	}
	for format, want := range cases {
		assert.Equal(t, want, fmt.Sprintf(format, a), "format %q", format)
	}
	// Negative zero-padding keeps the sign leftmost.
	assert.Equal(t, "-01234.6", fmt.Sprintf("%08.1f", a.Neg()))
	// Unknown verb reports the type.
	assert.Equal(t, "%!x(money.DecimalAmount=1234.56)", fmt.Sprintf("%x", a))
	// Formatting must not panic even for the largest value at high precision.
	big := NewDecimalAmount(maxDecimalAmountCoefficient, 0)
	assert.NotPanics(t, func() { _ = fmt.Sprintf("%.18f", big) })
}

// TestDecimalAmount_FormatPlusV protects that the '+' flag of the %v verb
// means "add field names" like everywhere in fmt, and not a plus sign.
// fmt passes the flag on to every field of a struct printed with %+v, so a
// struct with a DecimalAmount field printed as {T:+1234.50} in logs and test
// failures, unlike the int, float64, Amount, CentAmount and Rate fields next
// to it. The '+' flag of the other verbs still writes the sign.
func TestDecimalAmount_FormatPlusV(t *testing.T) {
	a := NewDecimalAmount(123450, 2)
	assert.Equal(t, "{T:1234.50}", fmt.Sprintf("%+v", struct{ T DecimalAmount }{a}))
	assert.Equal(t, "{T:1234.50 A:1234.50 C:1234.50 R:0.19 I:5}", fmt.Sprintf("%+v", struct {
		T DecimalAmount
		A Amount
		C CentAmount
		R Rate
		I int
	}{a, 1234.5, 123450, 0.19, 5}))
	assert.Equal(t, "1234.50", fmt.Sprintf("%+v", a))
	assert.Equal(t, "  1234.50", fmt.Sprintf("%+9v", a))
	assert.Equal(t, "Inf", fmt.Sprintf("%+v", DecimalAmountInf(1)))
	assert.Equal(t, fmt.Sprintf("% v", 5)[:1]+"1234.50", fmt.Sprintf("% v", a), "the space flag writes a space like for an int")

	assert.Equal(t, "+1234.50", fmt.Sprintf("%+s", a))
	assert.Equal(t, "+1234.50", fmt.Sprintf("%+f", a))
	assert.Equal(t, "+1235", fmt.Sprintf("%+d", a))
	assert.Equal(t, `"+1234.50"`, fmt.Sprintf("%+q", a))
	assert.Equal(t, "+Inf", fmt.Sprintf("%+f", DecimalAmountInf(1)))
}

func TestDecimalAmount_CmpEqual(t *testing.T) {
	// Same value, different scale.
	a := NewDecimalAmount(150, 2) // 1.50
	b := NewDecimalAmount(15, 1)  // 1.5
	assert.NotEqual(t, a, b, "different packed representation")
	assert.True(t, a.Equal(b), "equal value")
	assert.Equal(t, 0, a.Cmp(b))

	assert.Equal(t, -1, NewDecimalAmount(149, 2).Cmp(b))
	assert.Equal(t, +1, NewDecimalAmount(151, 2).Cmp(b))
	assert.Equal(t, -1, NewDecimalAmount(-1, 0).Cmp(NewDecimalAmount(1, 0)))
	// Equal scale, differing coefficients exercise both fast-path branches.
	assert.Equal(t, +1, NewDecimalAmount(200, 2).Cmp(NewDecimalAmount(100, 2)))
	assert.Equal(t, -1, NewDecimalAmount(100, 2).Cmp(NewDecimalAmount(200, 2)))
	// Large cross-scale comparison must not overflow.
	assert.Equal(t, +1, NewDecimalAmount(maxDecimalAmountCoefficient, 0).Cmp(NewDecimalAmount(1, 18)))
}

func TestDecimalAmount_AddSub(t *testing.T) {
	a := NewDecimalAmount(123, 2)  // 1.23
	b := NewDecimalAmount(4567, 4) // 0.4567
	sum := a.Add(b)
	assert.Equal(t, "1.6867", sum.String())
	assert.Equal(t, 4, sum.Scale())

	diff := a.Sub(b)
	assert.Equal(t, "0.7733", diff.String())

	// Adding opposite values yields zero at the larger scale.
	z := NewDecimalAmount(5, 2).Add(NewDecimalAmount(-5, 2))
	assert.True(t, z.IsZero())

	// Overflow of the integer part yields +Inf (or -Inf for negative operands).
	assert.True(t, NewDecimalAmount(maxDecimalAmountCoefficient, 0).Add(NewDecimalAmount(maxDecimalAmountCoefficient, 0)).IsInf(1))
	assert.True(t, NewDecimalAmount(minDecimalAmountCoefficient, 0).Add(NewDecimalAmount(minDecimalAmountCoefficient, 0)).IsInf(-1))
}

// TestDecimalAmount_AddScaleMismatch guards the regression where aligning a
// representable sum to the larger scale overflowed to ±Inf.
func TestDecimalAmount_AddScaleMismatch(t *testing.T) {
	// x + 0 is identity even when the zero carries a large scale (used to
	// return +Inf because 2.5 is not representable at scale 18).
	x := NewDecimalAmount(25, 1) // 2.5
	sum := x.Add(NewDecimalAmount(0, 18))
	assert.True(t, sum.IsFinite(), "x + 0 must stay finite")
	assert.True(t, x.Equal(sum), "x + 0 must equal x, got %s", sum)

	// Near-cancellation of large opposite-sign operands yields the small sum.
	got := NewDecimalAmount(28823037615171175, 0).Add(NewDecimalAmount(-288230376151711743, 1))
	assert.Equal(t, "0.7", got.String())

	// Sub inherits the fix.
	assert.True(t, x.Equal(x.Sub(NewDecimalAmount(0, 18))))
}

// TestDecimalAmount_AddOracle fuzzes Add against a big.Rat reference, including
// the representability boundary for the ±Inf result.
func TestDecimalAmount_AddOracle(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	randDec := func() DecimalAmount {
		return NewDecimalAmount(rng.Int63n(2*maxDecimalAmountCoefficient+1)-maxDecimalAmountCoefficient, rng.Intn(MaxDecimalAmountScale+1))
	}
	toRat := func(d DecimalAmount) *big.Rat {
		r := new(big.Rat).SetInt64(d.Coefficient())
		return r.Quo(r, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(d.Scale())), nil)))
	}
	maxc := big.NewInt(maxDecimalAmountCoefficient)
	representable := func(want *big.Rat) bool {
		for s := 0; s <= MaxDecimalAmountScale; s++ {
			scaled := new(big.Rat).Mul(want, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(s)), nil)))
			if scaled.IsInt() {
				return scaled.Num().CmpAbs(maxc) <= 0
			}
		}
		return false
	}
	for range 20000 {
		a, b := randDec(), randDec()
		got := a.Add(b)
		want := new(big.Rat).Add(toRat(a), toRat(b))
		if got.IsInf(0) {
			require.Falsef(t, representable(want), "Add(%s,%s)=Inf but %s is representable", a, b, want.FloatString(20))
			continue
		}
		require.Zerof(t, toRat(got).Cmp(want), "Add(%s,%s)=%s, want %s", a, b, got, want.FloatString(20))
	}
}

// TestDecimalAmount_MulDivOracle verifies the max-precision contract of Mul
// and Div against big.Rat: the result is exact whenever the true value is
// representable, rounding (half away from zero here) only touches the last
// representable digit, and ±Inf occurs only for a true integer-part overflow.
func TestDecimalAmount_MulDivOracle(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	randDec := func() DecimalAmount {
		// Mix small and full-range coefficients so exact results, forced
		// rounding and overflow all occur.
		coeff := rng.Int63n(2*maxDecimalAmountCoefficient+1) - maxDecimalAmountCoefficient
		if rng.Intn(2) == 0 {
			coeff = rng.Int63n(20001) - 10000
		}
		return NewDecimalAmount(coeff, rng.Intn(MaxDecimalAmountScale+1))
	}
	toRat := func(d DecimalAmount) *big.Rat {
		r := new(big.Rat).SetInt64(d.Coefficient())
		return r.Quo(r, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(d.Scale())), nil)))
	}
	maxc := big.NewInt(maxDecimalAmountCoefficient)
	check := func(op string, a, b, got DecimalAmount, want *big.Rat) {
		t.Helper()
		if got.IsInf(0) {
			// ±Inf only when even the integer part exceeds the coefficient range.
			require.Truef(t, new(big.Rat).Abs(want).Cmp(new(big.Rat).SetInt(maxc)) > 0,
				"%s(%s,%s)=Inf but |%s| fits the coefficient range", op, a, b, want.FloatString(25))
			return
		}
		if toRat(got).Cmp(want) == 0 {
			return // exact result
		}
		// Rounded result: the error is at most half an ulp of the result scale
		// (RoundHalfAwayFromZero) ...
		diff := new(big.Rat).Sub(toRat(got), want)
		diff.Abs(diff)
		halfUlp := big.NewRat(1, 2)
		halfUlp.Quo(halfUlp, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(got.Scale())), nil)))
		require.Truef(t, diff.Cmp(halfUlp) <= 0,
			"%s(%s,%s)=%s deviates from %s by more than half an ulp", op, a, b, got, want.FloatString(25))
		// ... and only happens because one more decimal place cannot fit:
		// rounding |want| half away from zero at scale+1 would exceed the
		// coefficient range, i.e. |want|·10^(scale+1) ≥ max + 1/2.
		if got.Scale() < MaxDecimalAmountScale {
			scaled := new(big.Rat).Abs(want)
			scaled.Mul(scaled, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(got.Scale()+1)), nil)))
			limit := new(big.Rat).Add(new(big.Rat).SetInt(maxc), big.NewRat(1, 2))
			require.Truef(t, scaled.Cmp(limit) >= 0,
				"%s(%s,%s)=%s was rounded although scale %d is not maximal", op, a, b, got, got.Scale())
		}
	}
	for range 20000 {
		a, b := randDec(), randDec()
		check("Mul", a, b, a.Mul(b, RoundHalfAwayFromZero), new(big.Rat).Mul(toRat(a), toRat(b)))
		if !b.IsZero() {
			check("Div", a, b, a.Div(b, RoundHalfAwayFromZero), new(big.Rat).Quo(toRat(a), toRat(b)))
		}
	}
}

func TestDecimalAmount_ScanStringValidate(t *testing.T) {
	var d DecimalAmount
	// validate=true rejects non-finite input (mirrors Amount.ScanString).
	assert.Error(t, d.ScanString("NaN", true))
	assert.Error(t, d.ScanString("Inf", true))
	assert.Error(t, d.ScanString("-Infinity", true))
	// validate=false still accepts it as a sentinel.
	require.NoError(t, d.ScanString("NaN", false))
	assert.True(t, d.IsNaN())
	// Finite values pass validation.
	require.NoError(t, d.ScanString("1.23", true))
	assert.Equal(t, "1.23", d.String())

	var ca CurrencyDecimalAmount
	assert.Error(t, ca.ScanString("EUR Inf", true))
	require.NoError(t, ca.ScanString("EUR 1.23", true))
	assert.Equal(t, "1.23", ca.Amount.String())
}

func TestDecimalAmount_MulInt(t *testing.T) {
	a := NewDecimalAmount(199, 2) // 1.99
	assert.Equal(t, "5.97", a.MulInt(3).String())
	assert.Equal(t, "-3.98", a.MulInt(-2).String())
	assert.Equal(t, "0.00", a.MulInt(0).String())
	assert.True(t, NewDecimalAmount(maxDecimalAmountCoefficient, 0).MulInt(2).IsInf(1))

	// MulInt64 takes the wider int64 and MulInt delegates to it.
	assert.Equal(t, "5.97", a.MulInt64(3).String())
	assert.Equal(t, a.MulInt(3), a.MulInt64(3))
	assert.True(t, NewDecimalAmount(maxDecimalAmountCoefficient, 0).MulInt64(2).IsInf(1))
	assert.True(t, NewDecimalAmount(minDecimalAmountCoefficient, 0).MulInt(2).IsInf(-1))

	// A coefficient overflow with exact trailing zeros reduces the scale
	// instead of overflowing to Inf.
	assert.Equal(t,
		NewDecimalAmount(maxDecimalAmountCoefficient, 0),
		NewDecimalAmount(maxDecimalAmountCoefficient, 2).MulInt(100))
}

func TestDecimalAmount_Mul(t *testing.T) {
	cases := []struct {
		a, b DecimalAmount
		want string
	}{
		// The exact product keeps the full precision: the result scale is the
		// sum of the operand scales.
		{NewDecimalAmount(150, 2), NewDecimalAmount(150, 2), "2.2500"},     // 1.50 * 1.50
		{NewDecimalAmount(10, 1), NewDecimalAmount(10, 1), "1.00"},         // 1.0 * 1.0
		{NewDecimalAmount(3, 0), NewDecimalAmount(4, 0), "12"},             // 3 * 4
		{NewDecimalAmount(-2, 0), NewDecimalAmount(150, 2), "-3.00"},       // -2 * 1.50
		{NewDecimalAmount(100, 2), NewDecimalAmount(119, 2), "1.1900"},     // 1.00 * 1.19
		{NewDecimalAmount(11, 1), NewDecimalAmount(11, 1), "1.21"},         // 1.1 * 1.1 stays exact
		{NewDecimalAmount(105, 4), NewDecimalAmount(105, 4), "0.00011025"}, // 0.0105²
	}
	for _, c := range cases {
		got := c.a.Mul(c.b, RoundHalfAwayFromZero)
		assert.Equal(t, c.want, got.String(), "%s * %s", c.a, c.b)
		assert.Equal(t, c.a.Scale()+c.b.Scale(), got.Scale())
	}

	// Large product whose exact 128-bit intermediate exceeds 64 bits and whose
	// coefficient at scale 18 exceeds the coefficient range: the scale is
	// reduced by stripping exact trailing zeros, losing no data.
	// 5.000000000 * 5.000000000 = 25 with 16 remaining zero decimals.
	x := NewDecimalAmount(5_000_000_000, 9)
	assert.Equal(t, "25.0000000000000000", x.Mul(x, RoundHalfAwayFromZero).String())
	assert.Equal(t, 16, x.Mul(x, RoundHalfAwayFromZero).Scale())

	// A product needing more than the representable precision is rounded with
	// the given mode at the largest scale that fits (this is the only case
	// where Mul rounds): 0.111111111111111111 * 0.5 has 19 decimal places.
	y := NewDecimalAmount(111_111_111_111_111_111, 18)
	assert.Equal(t, "0.055555555555555556", y.Mul(NewDecimalAmount(5, 1), RoundHalfAwayFromZero).String())
	assert.Equal(t, "0.055555555555555555", y.Mul(NewDecimalAmount(5, 1), RoundDown).String())

	// Overflow yields ±Inf by the product sign.
	assert.True(t, NewDecimalAmount(maxDecimalAmountCoefficient, 0).Mul(NewDecimalAmount(maxDecimalAmountCoefficient, 0), RoundHalfAwayFromZero).IsInf(1))
	assert.True(t, NewDecimalAmount(minDecimalAmountCoefficient, 0).Mul(NewDecimalAmount(maxDecimalAmountCoefficient, 0), RoundHalfAwayFromZero).IsInf(-1))
}

func TestDecimalAmount_Div(t *testing.T) {
	cases := []struct {
		a, b DecimalAmount
		want string
	}{
		// Terminating quotients are exact, with trailing zeros stripped down
		// to (at least) the preferred scale a.Scale()-b.Scale().
		{NewDecimalAmount(1000, 2), NewDecimalAmount(400, 2), "2.5"},           // 10.00 / 4.00
		{NewDecimalAmount(1000, 2), NewDecimalAmount(500, 2), "2"},             // 10.00 / 5.00
		{NewDecimalAmount(1000, 2), NewDecimalAmount(5, 0), "2.00"},            // 10.00 / 5 keeps the preferred 2 decimals
		{NewDecimalAmount(1000, 3), NewDecimalAmount(8, 0), "0.125"},           // 1.000 / 8
		{NewDecimalAmount(100, 2), NewDecimalAmount(8, 0), "0.125"},            // 1.00 / 8 extends beyond the preferred scale
		{NewDecimalAmount(1, 0), NewDecimalAmount(3, 5), "33333.333333333333"}, // 1 / 0.00003
		// Non-terminating quotients are rounded at the largest representable scale.
		{NewDecimalAmount(1000, 2), NewDecimalAmount(3, 0), "3.3333333333333333"},   // 10.00 / 3
		{NewDecimalAmount(10, 0), NewDecimalAmount(3, 0), "3.3333333333333333"},     // 10 / 3
		{NewDecimalAmount(-1000, 2), NewDecimalAmount(3, 0), "-3.3333333333333333"}, // -10.00 / 3
	}
	for _, c := range cases {
		got := c.a.Div(c.b, RoundHalfAwayFromZero)
		assert.Equal(t, c.want, got.String(), "%s / %s", c.a, c.b)
	}

	// Division by zero yields ±Inf, and 0/0 yields NaN.
	assert.True(t, NewDecimalAmount(1, 0).Div(NewDecimalAmount(0, 2), RoundHalfAwayFromZero).IsInf(1))
	assert.True(t, NewDecimalAmount(-1, 0).Div(NewDecimalAmount(0, 2), RoundHalfAwayFromZero).IsInf(-1))
	assert.True(t, NewDecimalAmount(0, 0).Div(NewDecimalAmount(0, 2), RoundHalfAwayFromZero).IsNaN())

	// A quotient whose integer part overflows the coefficient range yields ±Inf.
	huge := NewDecimalAmount(maxDecimalAmountCoefficient, 0)
	tiny := NewDecimalAmount(1, 18)
	assert.True(t, huge.Div(tiny, RoundHalfAwayFromZero).IsInf(1))
	assert.True(t, huge.Neg().Div(tiny, RoundHalfAwayFromZero).IsInf(-1))
}

func TestDecimalAmount_MulDivRoundingModes(t *testing.T) {
	// Mul and Div round only when the exact result needs more precision than
	// representable. 1/3 fills all 17 significant digits, so the mode decides
	// the last digit.
	assert.Equal(t, "0.33333333333333333", NewDecimalAmount(100, 2).Div(NewDecimalAmount(3, 0), RoundDown).String())
	assert.Equal(t, "0.33333333333333334", NewDecimalAmount(100, 2).Div(NewDecimalAmount(3, 0), RoundUp).String())

	// 0.111111111111111111 / 2 = 0.0555555555555555555 needs 19 decimal
	// places, one more than representable, so the dropped digit 5 is an exact
	// tie. The truncated quotient ...555 is odd, so RoundHalfToEven rounds up.
	tie := func(sign int64, mode RoundingMode) string {
		return NewDecimalAmount(sign*111_111_111_111_111_111, 18).
			Div(NewDecimalAmount(2, 0), mode).String()
	}
	const down, up = "0.055555555555555555", "0.055555555555555556"
	assert.Equal(t, up, tie(1, RoundHalfAwayFromZero))
	assert.Equal(t, up, tie(1, RoundHalfToEven)) // odd quotient rounds up to even
	assert.Equal(t, up, tie(1, RoundHalfUp))     // ties toward +Inf
	assert.Equal(t, down, tie(1, RoundHalfDown)) // ties toward -Inf
	assert.Equal(t, "-"+down, tie(-1, RoundHalfUp))
	assert.Equal(t, "-"+up, tie(-1, RoundHalfDown))
	assert.Equal(t, "-"+up, tie(-1, RoundHalfAwayFromZero))

	// Directed modes.
	assert.Equal(t, down, tie(1, RoundFloor))
	assert.Equal(t, up, tie(1, RoundCeil))
	assert.Equal(t, "-"+up, tie(-1, RoundFloor))
	assert.Equal(t, "-"+down, tie(-1, RoundCeil))
	assert.Equal(t, down, tie(1, RoundDown))
	assert.Equal(t, up, tie(1, RoundUp))

	assert.Equal(t, "RoundHalfToEven", RoundHalfToEven.String())
}

func TestDecimalAmount_Rounding(t *testing.T) {
	cases := []struct {
		in       DecimalAmount
		decimals int
		want     string
	}{
		{NewDecimalAmount(12345, 3), 2, "12.35"}, // 12.345 -> 12.35 (half away)
		{NewDecimalAmount(12344, 3), 2, "12.34"},
		{NewDecimalAmount(-12345, 3), 2, "-12.35"},
		{NewDecimalAmount(125, 2), 1, "1.3"},    // 1.25 -> 1.3 (half away from zero)
		{NewDecimalAmount(150, 2), 4, "1.5000"}, // padding
		{NewDecimalAmount(19, 1), 0, "2"},       // 1.9 -> 2
		{NewDecimalAmount(-15, 1), 0, "-2"},     // -1.5 -> -2 (half away)
	}
	for _, c := range cases {
		got := c.in.RoundToDecimals(c.decimals, RoundHalfAwayFromZero).String()
		assert.Equal(t, c.want, got, "%s round to %d", c.in, c.decimals)
	}
	assert.Equal(t, "1.25", NewDecimalAmount(12500, 4).RoundToCents(RoundHalfAwayFromZero).String())
	assert.Equal(t, "2", NewDecimalAmount(150, 2).RoundToInt(RoundHalfAwayFromZero).String())

	// RoundToDecimals honors the rounding mode.
	assert.Equal(t, "12.34", NewDecimalAmount(12345, 3).RoundToDecimals(2, RoundHalfToEven).String()) // 12.345 -> 12.34 (even)
	assert.Equal(t, "12.35", NewDecimalAmount(12350, 3).RoundToDecimals(2, RoundUp).String())
	assert.Equal(t, "12.34", NewDecimalAmount(12345, 3).RoundToDecimals(2, RoundDown).String())
	assert.Equal(t, "-12.35", NewDecimalAmount(-12341, 3).RoundToDecimals(2, RoundFloor).String())
}

func TestDecimalAmount_FloatAndAmount(t *testing.T) {
	a := NewDecimalAmount(123456, 2)
	assert.InDelta(t, 1234.56, a.Float(), 1e-9)
	assert.InDelta(t, 1234.56, float64(a.Amount()), 1e-9)
}

func TestDecimalAmount_JSON(t *testing.T) {
	a := NewDecimalAmount(123456, 2)
	data, err := json.Marshal(a)
	require.NoError(t, err)
	assert.Equal(t, "1234.56", string(data)) // unquoted number

	var got DecimalAmount
	require.NoError(t, json.Unmarshal([]byte("1234.56"), &got))
	assert.True(t, a.Equal(got))

	// Accept quoted string too.
	got = DecimalAmount{}
	require.NoError(t, json.Unmarshal([]byte(`"1234.56"`), &got))
	assert.Equal(t, "1234.56", got.String())

	// null and "" decode to zero.
	got = NewDecimalAmount(1, 0)
	require.NoError(t, json.Unmarshal([]byte("null"), &got))
	assert.True(t, got.IsZero())

	got = NewDecimalAmount(1, 0)
	require.NoError(t, json.Unmarshal([]byte(`""`), &got))
	assert.True(t, got.IsZero())

	// Escape-sequence decoding and the struct round-trip are covered by
	// TestDecimalAmount_UnmarshalJSONAcceptedForms and
	// TestDecimalAmount_JSONRoundTripInStruct.
}

func TestDecimalAmount_Text(t *testing.T) {
	a := NewDecimalAmount(-5, 3)
	text, err := a.MarshalText()
	require.NoError(t, err)
	assert.Equal(t, "-0.005", string(text))

	var got DecimalAmount
	require.NoError(t, got.UnmarshalText(text))
	assert.Equal(t, a, got)

	got = NewDecimalAmount(1, 0)
	require.NoError(t, got.UnmarshalText(nil))
	assert.True(t, got.IsZero())
}

func TestDecimalAmount_Binary(t *testing.T) {
	for _, a := range []DecimalAmount{
		NewDecimalAmount(0, 0),
		NewDecimalAmount(123456, 2),
		NewDecimalAmount(-123456, 2),
		NewDecimalAmount(maxDecimalAmountCoefficient, 18),
		NewDecimalAmount(minDecimalAmountCoefficient, 18),
	} {
		data, err := a.MarshalBinary()
		require.NoError(t, err)
		assert.Len(t, data, 8)

		var got DecimalAmount
		require.NoError(t, got.UnmarshalBinary(data))
		assert.Equal(t, a, got, "binary round-trip of %s", a)
	}

	var got DecimalAmount
	assert.Error(t, got.UnmarshalBinary([]byte{1, 2, 3}))
	// A non-canonical scale (19..30 is never emitted) is rejected as corrupt.
	badScale := make([]byte, 8)
	badScale[7] = 19
	assert.Error(t, got.UnmarshalBinary(badScale))
	// An out-of-range coefficient (-2^58, one below the valid minimum) is
	// rejected so it can never break the Neg/Abs invariant. 0x80.. decodes to
	// scale 0, coefficient -2^58.
	assert.Error(t, got.UnmarshalBinary([]byte{0x80, 0, 0, 0, 0, 0, 0, 0}))
}

func TestDecimalAmount_SQL(t *testing.T) {
	a := NewDecimalAmount(123456, 2)
	v, err := a.Value()
	require.NoError(t, err)
	assert.Equal(t, "1234.56", v)
	assert.IsType(t, driver.Value(""), v)

	// A driver may hand a numeric column over in a locale-specific spelling;
	// the remaining driver.Value types are covered by
	// TestDecimalAmount_ScanSQLTypes.
	var got DecimalAmount
	require.NoError(t, got.Scan([]byte("1.234,56")))
	assert.Equal(t, "1234.56", got.String())
}

func TestNullableDecimalAmount(t *testing.T) {
	// Non-null round-trips through JSON as a number.
	n := NewDecimalAmount(123456, 2).Nullable()
	data, err := json.Marshal(n)
	require.NoError(t, err)
	assert.Equal(t, "1234.56", string(data))

	// Null marshals to JSON null.
	var null NullableDecimalAmount
	data, err = json.Marshal(null)
	require.NoError(t, err)
	assert.Equal(t, "null", string(data))

	// FromPtr with nil is null.
	assert.True(t, NullableDecimalAmountFromPtr(nil).IsNull())
	a := NewDecimalAmount(1, 0)
	assert.True(t, NullableDecimalAmountFromPtr(&a).IsNotNull())

	// SQL Value/Scan through the nullable wrapper.
	v, err := n.Value()
	require.NoError(t, err)
	assert.Equal(t, "1234.56", v)

	var scanned NullableDecimalAmount
	require.NoError(t, scanned.Scan("9.99"))
	assert.True(t, scanned.IsNotNull())
	assert.Equal(t, "9.99", scanned.Get().String())

	require.NoError(t, scanned.Scan(nil))
	assert.True(t, scanned.IsNull())
}

func TestDecimalAmount_ScanString(t *testing.T) {
	var a DecimalAmount
	require.NoError(t, a.ScanString("1.234,56", true))
	assert.Equal(t, "1234.56", a.String())
	assert.Error(t, a.ScanString("not a number", false))
}

func TestDecimalAmountFrom(t *testing.T) {
	// Integers convert exactly with scale 0.
	assert.Equal(t, NewDecimalAmount(42, 0), DecimalAmountFrom(42))
	assert.Equal(t, NewDecimalAmount(-42, 0), DecimalAmountFrom(int8(-42)))
	assert.Equal(t, NewDecimalAmount(65535, 0), DecimalAmountFrom(uint16(65535)))
	assert.Equal(t, NewDecimalAmount(maxDecimalAmountCoefficient, 0), DecimalAmountFrom(int64(maxDecimalAmountCoefficient)))
	// An integer outside the coefficient range maps to ±Inf instead of panicking.
	assert.True(t, DecimalAmountFrom(int64(math.MaxInt64)).IsInf(1))
	assert.True(t, DecimalAmountFrom(int64(math.MinInt64)).IsInf(-1))
	assert.True(t, DecimalAmountFrom(uint64(math.MaxUint64)).IsInf(1))

	// Floats convert via their shortest round-tripping decimal representation.
	assert.Equal(t, "1234.567", DecimalAmountFrom(1234.567).String())
	assert.Equal(t, "0.1", DecimalAmountFrom(0.1).String())
	assert.Equal(t, "0.5", DecimalAmountFrom(0.5).String())
	// float32 uses the float32 shortest representation, not the float64 one.
	assert.Equal(t, "0.1", DecimalAmountFrom(float32(0.1)).String())
	// Amount and Rate convert like float64.
	assert.Equal(t, "1234.56", DecimalAmountFrom(Amount(1234.56)).String())
	assert.Equal(t, "1.19", DecimalAmountFrom(Rate(1.19)).String())
	// Non-finite floats map to the sentinels.
	assert.True(t, DecimalAmountFrom(math.NaN()).IsNaN())
	assert.True(t, DecimalAmountFrom(math.Inf(-1)).IsInf(-1))
	// A float needing more than 18 fractional digits is rounded at scale 18.
	assert.True(t, DecimalAmountFrom(1e-19).IsZero())
	// A float too large for the coefficient range maps to +Inf.
	assert.True(t, DecimalAmountFrom(1e30).IsInf(1))
}

// TestDecimalAmount_MarshalJSONValidNumber guards that MarshalJSON always emits
// a token the standard library re-parses as the same number.
func TestDecimalAmount_MarshalJSONValidNumber(t *testing.T) {
	for _, a := range []DecimalAmount{
		NewDecimalAmount(0, 0),
		NewDecimalAmount(-5, 3),
		NewDecimalAmount(maxDecimalAmountCoefficient, 2),
	} {
		data, err := json.Marshal(a)
		require.NoError(t, err)
		assert.True(t, json.Valid(data), "invalid JSON %q", data)
		assert.False(t, bytes.HasPrefix(data, []byte(`"`)), "should be a number, got %q", data)
	}
}

func TestDecimalAmount_nonFiniteNoPanic(t *testing.T) {
	nan := DecimalAmountNaN()
	posInf := DecimalAmountInf(1)
	negInf := DecimalAmountInf(-1)

	// Float()/Amount() must not panic on non-finite values (regression).
	assert.True(t, math.IsNaN(nan.Float()))
	assert.True(t, math.IsInf(posInf.Float(), 1))
	assert.True(t, math.IsInf(negInf.Float(), -1))
	assert.True(t, math.IsNaN(float64(nan.Amount())))
	assert.True(t, math.IsInf(float64(posInf.Amount()), 1))
	assert.True(t, math.IsInf(float64(CurrencyDecimalAmountEUR(posInf).CurrencyAmount().Amount), 1))

	// Rate methods on a non-finite receiver propagate instead of panicking.
	assert.True(t, posInf.MultipliedByRate(Rate(2)).IsInf(1))
	assert.True(t, negInf.DividedByRate(Rate(2)).IsInf(-1))
	assert.True(t, nan.Percentage(50).IsNaN())

	// fmt: non-finite tokens are space-padded (never zero-padded) and honor the
	// sign flag on +Inf, matching the standard library.
	assert.Equal(t, "     Inf", fmt.Sprintf("%08.2f", posInf))
	assert.Equal(t, "    -Inf", fmt.Sprintf("%8.2f", negInf))
	assert.Equal(t, "     NaN", fmt.Sprintf("%08.2f", nan))
	assert.Equal(t, "+Inf", fmt.Sprintf("%+f", posInf))
	assert.Equal(t, "Inf   ", fmt.Sprintf("%-6.2f", posInf))
	// The padded token still round-trips.
	rt, err := ParseDecimalAmount("Inf")
	require.NoError(t, err)
	assert.True(t, rt.IsInf(1))

	// Scan(float64) rounds a value that needs >18 decimals instead of erroring.
	var scanned DecimalAmount
	require.NoError(t, scanned.Scan(1e-19))
	assert.True(t, scanned.IsZero())
	require.NoError(t, scanned.Scan(12.5))
	assert.Equal(t, "12.5", scanned.String())
}

// floatToDecimalOracle is an independent big.Rat reference for
// decimalFromFloatRounded, used to validate its digit string implementation.
//
// It rounds the shortest decimal representation of f, not the exact binary
// value that big.Rat.SetFloat64 would give. The shortest decimal is the
// literal a human typed or a JSON number carried, and the one that parses
// back to f, so it is the value the amount was meant to have: 0.145 has to
// round to 0.15 even though its float64 is 0.14499999999999999001. Rounding
// the binary value made Amount.DecimalAmount disagree with Amount.CentAmount,
// Cents, RoundToCents and the formatting methods on such ties.
func floatToDecimalOracle(f float64, scale int, mode RoundingMode) DecimalAmount {
	switch {
	case math.IsNaN(f):
		return DecimalAmountNaN()
	case math.IsInf(f, 0):
		return decimalInf(math.Signbit(f))
	}
	r, ok := new(big.Rat).SetString(strconv.FormatFloat(f, 'g', -1, 64))
	if !ok {
		panic("big.Rat can't parse the shortest decimal of " + strconv.FormatFloat(f, 'g', -1, 64))
	}
	pow := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scale)), nil)
	r.Mul(r, new(big.Rat).SetInt(pow))
	num, den := r.Num(), r.Denom()
	quo, rem := new(big.Int), new(big.Int)
	quo.QuoRem(num, den, rem)
	negative := num.Sign() < 0
	if rem.Sign() != 0 {
		twiceRem := new(big.Int).Lsh(new(big.Int).Abs(rem), 1)
		if roundAwayFromZero(mode, negative, quo.Bit(0) == 1, twiceRem.Cmp(den)) {
			if negative {
				quo.Sub(quo, big.NewInt(1))
			} else {
				quo.Add(quo, big.NewInt(1))
			}
		}
	}
	if !quo.IsInt64() {
		return decimalInf(negative)
	}
	c := quo.Int64()
	if c < minDecimalAmountCoefficient || c > maxDecimalAmountCoefficient {
		return decimalInf(negative)
	}
	return packDecimalAmount(c, scale)
}

func TestDecimalAmount_FromFloatOracle(t *testing.T) {
	values := []float64{
		0, math.Copysign(0, -1), 1, -1, 0.5, -0.5, 0.25, 0.125, 0.0625,
		1.5, 2.5, 12.5, 0.375, 2.675, 1.005, 100.0 / 3, 1.0 / 3, 2.0 / 3,
		// Ties of the shortest decimal whose binary value is below the tie
		0.145, -0.145, 0.285, 1.115, 8.345, 1.0005, 1.45, -2.675,
		1234.56, -99.99, 0.1, 0.2, 0.3, 9.99999999, 123456789.123456,
		1e-9, 1e-15, 1e-18, 1e-19, 1e-20, 5e-10,
		1e6, 1e12, 1e15, 1e17, 2.8e17, 1e18, 1e19, 1e30,
		math.SmallestNonzeroFloat64, math.MaxFloat64,
		math.Nextafter(0.5, 1), math.Nextafter(0.5, 0),
	}
	modes := []RoundingMode{
		RoundHalfAwayFromZero, RoundHalfToEven, RoundHalfUp, RoundHalfDown,
		RoundDown, RoundUp, RoundFloor, RoundCeil,
	}
	rng := rand.New(rand.NewSource(1))
	for range 4000 {
		// Add random floats across a wide exponent range, both signs.
		values = append(values, math.Ldexp(rng.Float64()-0.5, rng.Intn(200)-100))
	}
	for _, f := range values {
		for scale := 0; scale <= MaxDecimalAmountScale; scale++ {
			for _, mode := range modes {
				want := floatToDecimalOracle(f, scale, mode)
				got := decimalFromFloatRounded(f, 64, scale, mode)
				if want != got {
					t.Fatalf("fromFloat(%v, %d, %s) = %s (packed %d), want %s (packed %d)",
						f, scale, mode, got, got, want, want)
				}
			}
		}
	}
}

func TestDecimalAmount_CmpInt128(t *testing.T) {
	// Exercise the 128-bit cross-scale comparison path with signs and magnitudes.
	cases := []struct {
		a, b DecimalAmount
		want int
	}{
		{NewDecimalAmount(150, 2), NewDecimalAmount(15, 1), 0},    // 1.50 == 1.5
		{NewDecimalAmount(151, 2), NewDecimalAmount(15, 1), 1},    // 1.51 > 1.5
		{NewDecimalAmount(-151, 2), NewDecimalAmount(-15, 1), -1}, // -1.51 < -1.5
		{NewDecimalAmount(-1, 0), NewDecimalAmount(1, 5), -1},     // negative < positive
		{NewDecimalAmount(0, 0), NewDecimalAmount(0, 8), 0},       // zeros equal across scales
		{NewDecimalAmount(maxDecimalAmountCoefficient, 0), NewDecimalAmount(1, 18), 1},
		{NewDecimalAmount(minDecimalAmountCoefficient, 0), NewDecimalAmount(-1, 18), -1},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, c.a.Cmp(c.b), "%s cmp %s", c.a, c.b)
		assert.Equal(t, -c.want, c.b.Cmp(c.a), "%s cmp %s (reversed)", c.b, c.a)
	}
}

func TestDecimalAmount_sentinels(t *testing.T) {
	nan := DecimalAmountNaN()
	posInf := DecimalAmountInf(1)
	negInf := DecimalAmountInf(-1)
	fin := NewDecimalAmount(150, 2)

	// Predicates.
	for _, s := range []DecimalAmount{nan, posInf, negInf} {
		assert.False(t, s.IsFinite())
		assert.False(t, s.Valid())
		assert.False(t, s.IsZero())
	}
	assert.True(t, fin.IsFinite())
	assert.True(t, nan.IsNaN())
	assert.True(t, posInf.IsInf(1))
	assert.True(t, posInf.IsInf(0))
	assert.False(t, posInf.IsInf(-1))
	assert.True(t, negInf.IsInf(-1))
	assert.False(t, nan.IsInf(0))

	// Sign/Signbit.
	assert.Equal(t, 1, posInf.Sign())
	assert.Equal(t, -1, negInf.Sign())
	assert.Equal(t, 0, nan.Sign())
	assert.True(t, negInf.Signbit())

	// Neg/Abs.
	assert.True(t, posInf.Neg().IsInf(-1))
	assert.True(t, negInf.Abs().IsInf(1))
	assert.True(t, nan.Neg().IsNaN())
	assert.True(t, nan.Abs().IsNaN())

	// Strings.
	assert.Equal(t, "NaN", nan.String())
	assert.Equal(t, "Inf", posInf.String())
	assert.Equal(t, "-Inf", negInf.String())
	assert.Equal(t, "money.DecimalAmountInf(1)", fmt.Sprintf("%#v", posInf))
	assert.Equal(t, "Inf", fmt.Sprintf("%.2f", posInf))
	assert.Equal(t, "  -Inf", fmt.Sprintf("%6s", negInf))

	// Total order via Cmp: -Inf < finite < +Inf < NaN.
	assert.Equal(t, -1, negInf.Cmp(fin))
	assert.Equal(t, -1, fin.Cmp(posInf))
	assert.Equal(t, -1, posInf.Cmp(nan))
	assert.Equal(t, 0, nan.Cmp(DecimalAmountNaN()))
	assert.True(t, posInf.Equal(DecimalAmountInf(1)))

	// Propagation.
	assert.True(t, posInf.Add(fin).IsInf(1))
	assert.True(t, posInf.Add(negInf).IsNaN()) // +Inf + -Inf
	assert.True(t, nan.Add(fin).IsNaN())
	assert.True(t, posInf.Mul(NewDecimalAmount(0, 0), RoundHalfAwayFromZero).IsNaN()) // Inf * 0
	assert.True(t, nan.Mul(fin, RoundHalfAwayFromZero).IsNaN())
	assert.True(t, posInf.Mul(negInf, RoundHalfAwayFromZero).IsInf(-1)) // +Inf * -Inf
	assert.True(t, negInf.Mul(fin, RoundHalfAwayFromZero).IsInf(-1))    // -Inf * positive finite
	assert.True(t, posInf.Div(posInf, RoundHalfAwayFromZero).IsNaN())   // Inf / Inf
	assert.True(t, fin.Div(posInf, RoundHalfAwayFromZero).IsZero())     // finite / Inf
	assert.True(t, negInf.Div(fin, RoundHalfAwayFromZero).IsInf(-1))    // -Inf / positive finite
	assert.True(t, nan.Div(fin, RoundHalfAwayFromZero).IsNaN())
	assert.True(t, nan.RoundToCents(RoundHalfAwayFromZero).IsNaN())

	// MulInt on non-finite: NaN propagates, Inf × 0 is NaN, sign follows n.
	assert.True(t, nan.MulInt(5).IsNaN())
	assert.True(t, posInf.MulInt(0).IsNaN())
	assert.True(t, posInf.MulInt(3).IsInf(1))
	assert.True(t, posInf.MulInt(-3).IsInf(-1))

	// JSON round-trips through quoted strings.
	for _, s := range []DecimalAmount{nan, posInf, negInf} {
		data, err := json.Marshal(s)
		require.NoError(t, err)
		assert.True(t, json.Valid(data), "invalid JSON %q", data)
		var got DecimalAmount
		require.NoError(t, json.Unmarshal(data, &got))
		assert.Equal(t, s, got, "JSON round-trip of %s", s)
	}

	// Binary round-trips.
	for _, s := range []DecimalAmount{nan, posInf, negInf} {
		data, err := s.MarshalBinary()
		require.NoError(t, err)
		var got DecimalAmount
		require.NoError(t, got.UnmarshalBinary(data))
		assert.Equal(t, s, got, "binary round-trip of %s", s)
	}

	// SQL uses PostgreSQL numeric literals and round-trips.
	for _, tc := range []struct {
		in  DecimalAmount
		sql string
	}{
		{posInf, "Infinity"},
		{negInf, "-Infinity"},
		{nan, "NaN"},
	} {
		v, err := tc.in.Value()
		require.NoError(t, err)
		assert.Equal(t, tc.sql, v)
		var scanned DecimalAmount
		require.NoError(t, scanned.Scan(tc.sql))
		assert.Equal(t, tc.in, scanned, "SQL round-trip of %s", tc.in)
	}
}

func TestDecimalAmount_accessors(t *testing.T) {
	assert.Equal(t, "42", DecimalAmountFrom(42).String())

	pos := NewDecimalAmount(150, 2)
	neg := NewDecimalAmount(-150, 2)
	zero := DecimalAmount{}

	assert.Equal(t, +1, pos.Sign())
	assert.Equal(t, -1, neg.Sign())
	assert.Equal(t, 0, zero.Sign())

	assert.False(t, pos.Signbit())
	assert.True(t, neg.Signbit())

	assert.Equal(t, pos, pos.Abs())
	assert.Equal(t, pos, neg.Abs())
	assert.Equal(t, neg, pos.Neg())

	assert.Equal(t, pos, *pos.Ptr())

	// JSONSchema allows a number (finite) or a string (non-finite tokens).
	schema := DecimalAmount{}.JSONSchema()
	require.Len(t, schema.OneOf, 2)
	assert.Equal(t, "number", schema.OneOf[0].Type)
	assert.Equal(t, "string", schema.OneOf[1].Type)
}

func TestDecimalAmount_AmountInterop(t *testing.T) {
	d := NewDecimalAmount(123456, 2)
	assert.InDelta(t, 1234.56, float64(d.Amount()), 1e-9)

	// DecimalAmountFrom converts an Amount via its shortest exact decimal;
	// round explicitly for a fixed scale.
	got := DecimalAmountFrom(Amount(1234.567)).RoundToDecimals(2, RoundHalfAwayFromZero)
	assert.Equal(t, "1234.57", got.String())

	// Amount.DecimalAmount rounds the same shortest decimal in one step,
	// so both agree also on ties whose binary value is below the tie.
	assert.Equal(t, "1234.57", Amount(1234.567).DecimalAmount(2, RoundHalfAwayFromZero).String())
	assert.Equal(t, "0.15", Amount(0.145).DecimalAmount(2, RoundHalfAwayFromZero).String())
	// A non-finite Amount maps to the matching sentinel instead of panicking.
	assert.True(t, Amount(math.Inf(1)).DecimalAmount(2, RoundHalfAwayFromZero).IsInf(1))
	assert.True(t, Amount(math.NaN()).DecimalAmount(2, RoundHalfAwayFromZero).IsNaN())

	// Round-trip Amount -> DecimalAmount -> Amount.
	back := DecimalAmountFrom(d.Amount())
	assert.True(t, d.Equal(back))
}

func TestDecimalAmount_RateInterop(t *testing.T) {
	price := NewDecimalAmount(10000, 2) // 100.00

	// The result is the exact product with the shortest decimal of the rate,
	// without trailing zeros; round to the final precision explicitly at the end.
	product := price.MultipliedByRate(Rate(1.19))
	assert.Equal(t, "119", product.String())
	assert.Equal(t, "119.00", product.RoundToCents(RoundHalfAwayFromZero).String())
	// No float64 binary noise: 0.10 * 3 in float64 is 0.30000000000000004,
	// the exact product is 0.3.
	exact := NewDecimalAmount(10, 2).MultipliedByRate(Rate(3))
	assert.Equal(t, "0.3", exact.String())
	assert.Equal(t, "0.30", exact.RoundToCents(RoundHalfAwayFromZero).String())
	// Reverse: 119.00 / 1.19 -> 100.00 after rounding to cents.
	assert.Equal(t, "100.00", NewDecimalAmount(11900, 2).DividedByRate(Rate(1.19)).RoundToCents(RoundHalfAwayFromZero).String())
	// 19% of 100.00 -> 19.00 (shortest representation "19").
	assert.Equal(t, "19.00", price.Percentage(19).RoundToCents(RoundHalfAwayFromZero).String())
	// An exact product has no trailing zeros.
	assert.Equal(t, "250", price.MultipliedByRate(Rate(2.5)).String())

	// Dividing by a zero rate yields +Inf instead of panicking.
	assert.True(t, price.DividedByRate(Rate(0)).IsInf(1))

	// Documented: a rate whose shortest decimal has more than 18 decimals
	// can't be an exact DecimalAmount, so the result is the float64
	// product or quotient, rounded to the 18 decimals a DecimalAmount
	// holds, instead of an error or an overflowed scale.
	tiny := 1.2345678901234567e-5 // shortest decimal has 21 decimals
	one := NewDecimalAmount(1, 0)
	for name, got := range map[string]DecimalAmount{
		"MultipliedByRate": one.MultipliedByRate(Rate(tiny)),
		"Percentage":       one.Percentage(tiny * 100),
	} {
		assert.InDelta(t, tiny, got.Float(), 1e-18, name)
		assert.LessOrEqual(t, got.Scale(), MaxDecimalAmountScale, name)
	}
	assert.InDelta(t, 1/tiny, one.DividedByRate(Rate(tiny)).Float(), 1e-9)
}

// TestDecimalAmount_rateMethodsRoundShortestDecimal protects the rounding
// convention of the module, that a float is rounded by its shortest decimal
// representation half away from zero, for the float rate methods of the
// exact DecimalAmount. They computed a float64 product, so 3.00 * 0.145 was
// 0.43499999999999994 and rounded to 0.43 cents instead of the 0.44 of the
// exact 0.435, unlike CentAmount(300).MultipliedByRate(0.145). The rate is
// taken as its shortest decimal and the result is computed exactly.
func TestDecimalAmount_rateMethodsRoundShortestDecimal(t *testing.T) {
	tests := []struct {
		name      string
		got       DecimalAmount
		want      string
		wantCents string
	}{
		{name: "3.00 * 0.145", got: NewDecimalAmount(300, 2).MultipliedByRate(0.145), want: "0.435", wantCents: "0.44"},
		{name: "-3.00 * 0.145", got: NewDecimalAmount(-300, 2).MultipliedByRate(0.145), want: "-0.435", wantCents: "-0.44"},
		{name: "100 * 0.00145", got: NewDecimalAmount(100, 0).MultipliedByRate(0.00145), want: "0.145", wantCents: "0.15"},
		{name: "0.10 * 3", got: NewDecimalAmount(10, 2).MultipliedByRate(3), want: "0.3", wantCents: "0.30"},
		{name: "100.00 * 2.5", got: NewDecimalAmount(10000, 2).MultipliedByRate(2.5), want: "250", wantCents: "250.00"},
		{name: "0.17 / 0.272", got: NewDecimalAmount(17, 2).DividedByRate(0.272), want: "0.625", wantCents: "0.63"},
		{name: "1 / 3 at the largest scale that fits", got: NewDecimalAmount(1, 0).DividedByRate(3), want: "0.33333333333333333", wantCents: "0.33"},
		{name: "25.00 * 1.14%", got: NewDecimalAmount(2500, 2).Percentage(1.14), want: "0.285", wantCents: "0.29"},
		{name: "1.00 * 14.5%", got: NewDecimalAmount(100, 2).Percentage(14.5), want: "0.145", wantCents: "0.15"},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, tt.got.String(), tt.name)
		assert.Equal(t, tt.wantCents, tt.got.RoundToCents(RoundHalfAwayFromZero).String(), tt.name+" rounded to cents")
	}

	// A rate without an exact DecimalAmount still yields the float64 product
	assert.True(t, NewDecimalAmount(1, 0).MultipliedByRate(1e-20).IsZero(), "a rate beyond the scale")
	assert.True(t, NewDecimalAmount(1, 18).MultipliedByRate(1e18).Equal(NewDecimalAmount(1, 0)), "a rate beyond the coefficient range")

	// Rounded to cents the DecimalAmount and the CentAmount methods agree
	for _, cents := range []int64{100, 300, -300, 17, 2500, 1250} {
		d := NewDecimalAmount(cents, 2)
		for _, rate := range []Rate{0.145, 0.272, 0.0114, 1.19} {
			want := CentAmount(cents).MultipliedByRate(rate)
			got, err := d.MultipliedByRate(rate).CentAmount(RoundHalfAwayFromZero)
			if assert.NoError(t, err) {
				assert.Equal(t, want, got, "%v.MultipliedByRate(%v)", d, rate)
			}
			want = CentAmount(cents).DividedByRate(rate)
			got, err = d.DividedByRate(rate).CentAmount(RoundHalfAwayFromZero)
			if assert.NoError(t, err) {
				assert.Equal(t, want, got, "%v.DividedByRate(%v)", d, rate)
			}
		}
		for _, percent := range []float64{14.5, 27.2, 1.14, 119} {
			want := CentAmount(cents).Percentage(percent)
			got, err := d.Percentage(percent).CentAmount(RoundHalfAwayFromZero)
			if assert.NoError(t, err) {
				assert.Equal(t, want, got, "%v.Percentage(%v)", d, percent)
			}
		}
	}
}

// TestExactDecimalFromFloat_fastPathMatchesFormatted protects that the
// float64 fast path, which converts the rates of MultipliedByRate,
// DividedByRate and Percentage to their shortest decimal, never changes a
// rate. It is only allowed to skip formatting and parsing the shortest digits
// where it provably finds the identical coefficient and scale, so every
// float64 must convert exactly like its formatted digits parse, most of all
// the short decimals that rates are written with and their float64 neighbors,
// whose shortest decimals have 16 or 17 digits that need not be unique.
func TestExactDecimalFromFloat_fastPathMatchesFormatted(t *testing.T) {
	check := func(f float64) {
		t.Helper()
		got, gotOK := exactDecimalFromFloat(f)
		want, wantOK := exactDecimalFromFloatFormatted(f)
		if got != want || gotOK != wantOK {
			t.Fatalf("exactDecimalFromFloat(%v) = %v, %t, formatted digits parse to %v, %t", f, got, gotOK, want, wantOK)
		}
	}
	// checkNeighbors checks f with both signs and its float64 neighbors
	checkNeighbors := func(f float64) {
		t.Helper()
		for _, g := range []float64{f, math.Nextafter(f, math.Inf(1)), math.Nextafter(f, math.Inf(-1))} {
			check(g)
			check(-g)
		}
	}
	for _, f := range []float64{
		0, 0.1, 0.3, 0.1 + 0.2, 0.145, 1.005, 1.0845, 0.92137, 1.19, 19, 1e-18,
		1.2345678901234567e-5, 5e-324, 2.2250738585072014e-308, 1e-300, 1e300,
		math.MaxFloat64, math.Inf(1), math.NaN(), 0x1p52 - 0.5, 0x1p52, 0x1p53,
	} {
		checkNeighbors(f)
	}
	for exp := -25; exp <= 25; exp++ {
		checkNeighbors(math.Pow10(exp))
		checkNeighbors(math.Ldexp(1, 3*exp))
	}

	rng := rand.New(rand.NewSource(4711))
	for range 20_000 {
		// A decimal of up to 17 significant digits at up to 21 decimal places
		digits, scale := 1+rng.Intn(17), rng.Intn(22)
		f, err := strconv.ParseFloat(fmt.Sprintf("%de-%d", rng.Int63n(int64(math.Pow10(digits))), scale), 64)
		require.NoError(t, err)
		checkNeighbors(f)
		// A decimal of up to 15 digits scales to below 2^50, so the fast path
		// must take every rate written with them, which are all real rates.
		if _, _, ok := shortestDecimalFast(f); !ok && digits <= 15 && scale <= MaxDecimalAmountScale {
			t.Fatalf("shortestDecimalFast(%v) took the exact path", f)
		}
	}
	for range 2 * rateSweepSize() {
		switch rng.Intn(3) {
		case 0:
			check(math.Float64frombits(rng.Uint64()))
		case 1:
			check(math.Ldexp(1+rng.Float64(), rng.Intn(141)-70))
		default:
			// The product of a short decimal and a random factor
			check(float64(rng.Int63n(1e9)) / math.Pow10(rng.Intn(10)) * rng.Float64())
		}
	}
}

func TestDecimalAmount_CentAmount(t *testing.T) {
	tests := []struct {
		decimal  DecimalAmount
		rounding RoundingMode
		expected CentAmount
	}{
		{NewDecimalAmount(12345, 2), RoundHalfAwayFromZero, 12345},
		{NewDecimalAmount(123, 0), RoundHalfAwayFromZero, 12300},
		{NewDecimalAmount(1235, 1), RoundHalfAwayFromZero, 12350},
		{NewDecimalAmount(123455, 3), RoundHalfAwayFromZero, 12346},
		{NewDecimalAmount(123455, 3), RoundHalfToEven, 12346},
		{NewDecimalAmount(123465, 3), RoundHalfToEven, 12346},
		{NewDecimalAmount(123455, 3), RoundDown, 12345},
		{NewDecimalAmount(-123455, 3), RoundHalfAwayFromZero, -12346},
	}
	for _, test := range tests {
		t.Run(test.decimal.String(), func(t *testing.T) {
			cents, err := test.decimal.CentAmount(test.rounding)
			require.NoError(t, err)
			assert.Equal(t, test.expected, cents)
		})
	}

	// Non-finite and out of range values must fail loud
	// because CentAmount can't represent them.
	for _, decimal := range []DecimalAmount{
		DecimalAmountNaN(),
		DecimalAmountInf(1),
		DecimalAmountInf(-1),
		NewDecimalAmount(maxDecimalAmountCoefficient, 0),
	} {
		t.Run(decimal.String(), func(t *testing.T) {
			_, err := decimal.CentAmount(RoundHalfAwayFromZero)
			assert.Error(t, err)
		})
	}
}

// decimalAmountRoundTripValues returns a set of DecimalAmounts that covers every
// scale, both signs, the coefficient limits and the non-finite states, plus a
// deterministic random sample. It is the input for the round-trip tests below.
func decimalAmountRoundTripValues() []DecimalAmount {
	values := []DecimalAmount{
		DecimalAmountNaN(),
		DecimalAmountInf(1),
		DecimalAmountInf(-1),
	}
	coefficients := []int64{
		0, 1, -1, 5, 9, 10, 99, 100, 123, 1000, 1234, 100000, 999999,
		123456789, maxDecimalAmountCoefficient, minDecimalAmountCoefficient,
	}
	for scale := 0; scale <= MaxDecimalAmountScale; scale++ {
		for _, coeff := range coefficients {
			values = append(values, NewDecimalAmount(coeff, scale))
		}
	}
	rng := rand.New(rand.NewSource(20240614))
	for range 5000 {
		coeff := rng.Int63n(maxDecimalAmountCoefficient)
		if rng.Intn(2) == 0 {
			coeff = -coeff
		}
		values = append(values, NewDecimalAmount(coeff, rng.Intn(MaxDecimalAmountScale+1)))
	}
	return values
}

// TestDecimalAmount_JSONRoundTripComplete is the round-trip guarantee callers
// depend on when a DecimalAmount travels through a JSON API: decoding what
// MarshalJSON produced must restore the identical value AND scale, because the
// scale is part of the amount's meaning ("1.50" is a cent-precise price, "1.5"
// is not). Comparing the packed structs rather than using Equal is deliberate:
// Equal ignores the scale, so it would not catch a lost trailing zero.
func TestDecimalAmount_JSONRoundTripComplete(t *testing.T) {
	for _, want := range decimalAmountRoundTripValues() {
		data, err := json.Marshal(want)
		require.NoError(t, err, "marshal %#v", want)
		require.True(t, json.Valid(data), "marshal %#v produced invalid JSON %q", want, data)

		var got DecimalAmount
		require.NoError(t, json.Unmarshal(data, &got), "unmarshal %q", data)
		require.Equal(t, want, got, "JSON round-trip of %q", data)

		// Re-marshalling must be byte-identical, so a value can survive any
		// number of hops through JSON without drifting.
		again, err := json.Marshal(got)
		require.NoError(t, err)
		require.Equal(t, string(data), string(again), "re-marshal of %q", data)

		// The quoted string form of the same value must decode identically,
		// so producers may send either a JSON number or a JSON string.
		quoted, err := json.Marshal(want.String())
		require.NoError(t, err)
		got = DecimalAmount{}
		require.NoError(t, json.Unmarshal(quoted, &got), "unmarshal %q", quoted)
		require.Equal(t, want, got, "JSON round-trip of %q", quoted)
	}
}

// TestDecimalAmount_JSONRoundTripInStruct guards the round trip through the
// struct field path, where encoding/json wraps the value differently than for a
// top-level document.
func TestDecimalAmount_JSONRoundTripInStruct(t *testing.T) {
	type wrap struct {
		Price    DecimalAmount         `json:"price"`
		Discount NullableDecimalAmount `json:"discount"`
		Fee      NullableDecimalAmount `json:"fee"`
	}
	want := wrap{
		Price:    NewDecimalAmount(99999, 2),
		Discount: NewDecimalAmount(-150, 3).Nullable(),
	}
	data, err := json.Marshal(want)
	require.NoError(t, err)
	assert.JSONEq(t, `{"price":999.99,"discount":-0.150,"fee":null}`, string(data))

	var got wrap
	require.NoError(t, json.Unmarshal(data, &got))
	assert.Equal(t, want, got)
	assert.True(t, got.Fee.IsNull())
}

// TestDecimalAmount_UnmarshalJSONAcceptedForms documents which encodings from
// foreign producers are accepted. The exponent forms matter because Go's own
// encoding/json emits them for float64 values outside 1e-6..1e21, and JavaScript
// producers emit them for small numbers, so rejecting them would break interop
// with services that model amounts as floats.
func TestDecimalAmount_UnmarshalJSONAcceptedForms(t *testing.T) {
	cases := []struct {
		json string
		want DecimalAmount
	}{
		// Plain JSON numbers.
		{`1234.56`, NewDecimalAmount(123456, 2)},
		{`-1234.56`, NewDecimalAmount(-123456, 2)},
		{`0`, NewDecimalAmount(0, 0)},
		{`0.00`, NewDecimalAmount(0, 2)},
		{`1000`, NewDecimalAmount(1000, 0)},
		// Exponent forms, applied exactly by shifting the scale.
		{`1e3`, NewDecimalAmount(1000, 0)},
		{`1.5e2`, NewDecimalAmount(150, 0)},
		{`1.5E+2`, NewDecimalAmount(150, 0)},
		{`-2e-2`, NewDecimalAmount(-2, 2)},
		{`1e-18`, NewDecimalAmount(1, 18)},
		{`10e-19`, NewDecimalAmount(1, 18)}, // trailing zero absorbs the extra scale
		// JSON strings, decoded to a Go string first and then parsed, which is
		// why locale separators and the non-finite tokens work here but not for
		// a bare JSON number.
		{`"1234.56"`, NewDecimalAmount(123456, 2)},
		{`"1.234,56"`, NewDecimalAmount(123456, 2)},
		{`"1,234.56"`, NewDecimalAmount(123456, 2)},
		{`"-0.005"`, NewDecimalAmount(-5, 3)},
		{`"1.5e2"`, NewDecimalAmount(150, 0)},
		{`"NaN"`, DecimalAmountNaN()},
		{`"Inf"`, DecimalAmountInf(1)},
		{`"-Inf"`, DecimalAmountInf(-1)},
		{`"Infinity"`, DecimalAmountInf(1)},
		{`"-Infinity"`, DecimalAmountInf(-1)},
		// Absent values decode to zero rather than failing.
		{`null`, DecimalAmount{}},
		{`""`, DecimalAmount{}},
	}
	for _, c := range cases {
		got := NewDecimalAmount(7, 1) // non-zero, so a no-op decode would fail
		require.NoError(t, json.Unmarshal([]byte(c.json), &got), "unmarshal %s", c.json)
		assert.Equal(t, c.want, got, "unmarshal %s", c.json)
	}

	// A conformant encoder may escape any character, so the quoted form has to
	// go through the standard library rather than just dropping the quotes.
	// This spells the leading 1 of "1.23" as 1, written numerically so the
	// Go source itself carries no escape.
	var got DecimalAmount
	escaped := string([]byte{'"', byte(92), 'u', '0', '0', '3', '1', '.', '2', '3', '"'})
	require.NoError(t, json.Unmarshal([]byte(escaped), &got))
	assert.Equal(t, NewDecimalAmount(123, 2), got)
}

// TestDecimalAmount_UnmarshalJSONErrors keeps unrepresentable or malformed input
// loud instead of silently decoding to zero, which would look like a legitimate
// amount to every caller downstream.
func TestDecimalAmount_UnmarshalJSONErrors(t *testing.T) {
	for _, s := range []string{
		`true`,
		`[]`,
		`{}`,
		`"abc"`,
		`1e18`,                  // exceeds the coefficient range
		`1e-19`,                 // exceeds MaxDecimalAmountScale
		`1.1234567890123456789`, // 19 decimals
		`999999999999999999`,    // 18 nines exceed the coefficient range
	} {
		got := NewDecimalAmount(7, 1)
		assert.Error(t, json.Unmarshal([]byte(s), &got), "expected error unmarshalling %s", s)
	}
}

// TestParseDecimalAmount_scientificNotation pins the exponent handling to exact
// coefficient/scale results: the exponent shifts the scale instead of going
// through a float64, so no precision is lost on the way.
func TestParseDecimalAmount_scientificNotation(t *testing.T) {
	cases := []struct {
		str   string
		coeff int64
		scale int
	}{
		{"1e3", 1000, 0},
		{"1E3", 1000, 0},
		{"1e0", 1, 0},
		{"1.5e2", 150, 0},
		{"1.5e1", 15, 0},
		{"1.5e0", 15, 1},
		{"1.5e-2", 15, 3},
		{"-1.5e-2", -15, 3},
		{"2.88230376151711743e17", maxDecimalAmountCoefficient, 0},
		{"1e17", 100000000000000000, 0},
		{"1e-18", 1, 18},
		{"100e-20", 1, 18}, // trailing zeros absorb the excess scale
		// A zero has no precision for the exponent to shift, so it keeps the
		// decimal places written in the mantissa. Anything else would make
		// ParseDecimalAmount("0e-30", 2) reject a zero that "0.00" accepts.
		{"0e-30", 0, 0},
		{"0e30", 0, 0},
		{"0.00e-30", 0, 2},
		// The exponent applies on top of the locale-aware separator detection.
		{"1.234,56e1", 123456, 1},
	}
	for _, c := range cases {
		a, err := ParseDecimalAmount(c.str)
		require.NoError(t, err, "ParseDecimalAmount(%q)", c.str)
		assert.Equal(t, c.coeff, a.Coefficient(), "coefficient of %q", c.str)
		assert.Equal(t, c.scale, a.Scale(), "scale of %q", c.str)
	}

	// acceptedDecimals is checked against the scale of the result, not against
	// the decimals written in the mantissa.
	a, err := ParseDecimalAmount("1.5e1", 0)
	require.NoError(t, err)
	assert.Equal(t, "15", a.String())
	_, err = ParseDecimalAmount("1.5e1", 1)
	assert.Error(t, err)

	// Exponent forms that float.ParseDetails would accept but whose digits
	// cannot be attributed to the coefficient must fail rather than parse to
	// something arbitrary.
	for _, s := range []string{"1e1e1", "1 e3", "1e+1e2"} {
		_, err := ParseDecimalAmount(s)
		assert.Error(t, err, "expected error parsing %q", s)
	}
}

// TestDecimalAmount_SQLRoundTripComplete is the database counterpart of the JSON
// round trip: what Value writes must Scan back with the identical value and
// scale, for finite and non-finite amounts alike.
func TestDecimalAmount_SQLRoundTripComplete(t *testing.T) {
	for _, want := range decimalAmountRoundTripValues() {
		v, err := want.Value()
		require.NoError(t, err, "Value of %#v", want)
		require.IsType(t, "", v, "Value of %#v must be a string", want)

		var got DecimalAmount
		require.NoError(t, got.Scan(v), "scan %v", v)
		require.Equal(t, want, got, "SQL round-trip of %v", v)

		// Drivers hand text columns over as []byte just as often as string.
		got = DecimalAmount{}
		require.NoError(t, got.Scan([]byte(v.(string))), "scan []byte %v", v)
		require.Equal(t, want, got, "SQL round-trip of []byte %v", v)
	}
}

// TestDecimalAmount_ScanSQLTypes covers the driver.Value types a numeric column
// can arrive as. numeric/decimal comes back as string or []byte, an integer
// column as int64 and float8/real as float64, and all of them must land on the
// same amount.
func TestDecimalAmount_ScanSQLTypes(t *testing.T) {
	cases := []struct {
		src  any
		want DecimalAmount
	}{
		// numeric/decimal as text.
		{"1234.56", NewDecimalAmount(123456, 2)},
		{[]byte("1234.56"), NewDecimalAmount(123456, 2)},
		{"-0.005", NewDecimalAmount(-5, 3)},
		{"1234.5600", NewDecimalAmount(12345600, 4)}, // numeric keeps its scale
		// float8 text output uses scientific notation for small magnitudes.
		{"1.5e-5", NewDecimalAmount(15, 6)},
		{[]byte("1.5e-5"), NewDecimalAmount(15, 6)},
		// integer columns.
		{int64(42), NewDecimalAmount(42, 0)},
		{int64(-42), NewDecimalAmount(-42, 0)},
		{int64(0), NewDecimalAmount(0, 0)},
		{int64(maxDecimalAmountCoefficient), NewDecimalAmount(maxDecimalAmountCoefficient, 0)},
		// float8/real columns, converted through the shortest exact decimal so
		// no binary noise leaks into the scale.
		{float64(12.5), NewDecimalAmount(125, 1)},
		{float64(0.1), NewDecimalAmount(1, 1)},
		{float64(-1234.56), NewDecimalAmount(-123456, 2)},
		{float64(0), NewDecimalAmount(0, 0)},
		{math.Inf(1), DecimalAmountInf(1)},
		{math.Inf(-1), DecimalAmountInf(-1)},
		// PostgreSQL numeric spells its non-finite values out in full.
		{"NaN", DecimalAmountNaN()},
		{"Infinity", DecimalAmountInf(1)},
		{"-Infinity", DecimalAmountInf(-1)},
	}
	for _, c := range cases {
		var got DecimalAmount
		require.NoError(t, got.Scan(c.src), "scan %#v", c.src)
		assert.Equal(t, c.want, got, "scan %#v", c.src)
	}

	var nan DecimalAmount
	require.NoError(t, nan.Scan(math.NaN()))
	assert.True(t, nan.IsNaN())

	// A float8 needing more than MaxDecimalAmountScale digits is rounded rather
	// than rejected, because float8 carries no exact decimal beyond that anyway.
	var rounded DecimalAmount
	require.NoError(t, rounded.Scan(1e-19))
	// Pin the scale, not just the zero-ness: IsZero cannot tell scale 0 from
	// scale 18, and the scale is what Value writes back to the column.
	assert.Equal(t, NewDecimalAmount(0, MaxDecimalAmountScale), rounded)

	// Values that cannot be represented must fail loud instead of saturating to
	// infinity, which would be written back to the database as "Infinity".
	var got DecimalAmount
	assert.Error(t, got.Scan(true))
	assert.Error(t, got.Scan(nil))
	assert.Error(t, got.Scan(int64(math.MaxInt64)))
	assert.Error(t, got.Scan(1e30))
	assert.Error(t, got.Scan(-1e30))
}

// TestParseDecimalAmount_exponentRejections covers the rejection paths of the
// exponent handling that the accepted-form tests never reach. Each input here
// is either unrepresentable or ambiguous, and a wrongly parsed amount is money
// silently gained or lost, so every one of them must fail loud.
func TestParseDecimalAmount_exponentRejections(t *testing.T) {
	for _, s := range []string{
		"1e1001",               // exponent beyond the ±1000 bound accepted by splitDecimalExponent
		"1e-1001",              // same bound on the negative side
		"-1e18",                // negative-scale folding overflows the coefficient range
		"10e-20",               // stripping the single trailing zero still leaves scale 19
		"12345678901234567890", // 20 digits overflow the int64 coefficient parse
		"e5",                   // an 'e' without a preceding digit is not an exponent
		"E5",                   // same for the upper case spelling
		"1.e5",                 // the '.' before the 'e' makes the exponent unattributable
	} {
		_, err := ParseDecimalAmount(s)
		assert.Error(t, err, "expected error parsing %q", s)
	}
}

// TestParseDecimalAmount_exponentFormVariants pins the spellings that SQL and
// JSON producers actually emit around an exponent: surrounding whitespace from
// padded text columns, an explicit '+' sign, a zero exponent, and the long
// "+Infinity" literal. They must parse to the same amounts as their canonical
// forms instead of being rejected as malformed.
func TestParseDecimalAmount_exponentFormVariants(t *testing.T) {
	cases := []struct {
		str   string
		coeff int64
		scale int
	}{
		{" 1e3 ", 1000, 0},    // whitespace padding around the whole literal
		{"1e+3", 1000, 0},     // explicit positive exponent sign
		{"1E+3", 1000, 0},     // upper case with sign
		{"1e-0", 1, 0},        // a zero exponent leaves the scale untouched
		{"1e07", 10000000, 0}, // leading zero in the exponent digits
		{"-0e-30", 0, 0},      // negative zero keeps the mantissa scale like +0
	}
	for _, c := range cases {
		a, err := ParseDecimalAmount(c.str)
		require.NoError(t, err, "ParseDecimalAmount(%q)", c.str)
		assert.Equal(t, c.coeff, a.Coefficient(), "coefficient of %q", c.str)
		assert.Equal(t, c.scale, a.Scale(), "scale of %q", c.str)
	}

	// Value emits "Infinity" for +Inf, but PostgreSQL also accepts and may
	// return the "+Infinity" spelling, so it has to read back as +Inf.
	a, err := ParseDecimalAmount("+Infinity")
	require.NoError(t, err)
	assert.True(t, a.IsInf(1))
}

// TestDecimalAmount_UnmarshalJSONMalformedString exercises the direct
// UnmarshalJSON entry point with byte slices that encoding/json would have
// rejected before ever calling it. Hand-rolled decoders and streaming parsers do
// call it directly, and a malformed token must return an error instead of
// leaving the destination half-written.
func TestDecimalAmount_UnmarshalJSONMalformedString(t *testing.T) {
	for _, data := range []string{
		`"1.2`,     // unterminated string
		`"\q"`,     // invalid escape sequence
		"\"\x00\"", // control character that JSON forbids unescaped
	} {
		got := NewDecimalAmount(7, 1)
		err := got.UnmarshalJSON([]byte(data))
		assert.Error(t, err, "expected error unmarshalling %s", data)
		// A failed decode must not clobber the destination, otherwise a
		// partially decoded document would leave a wrong amount behind.
		assert.Equal(t, NewDecimalAmount(7, 1), got, "destination changed by failed unmarshal of %s", data)
	}
}

// TestDecimalAmount_ScanRejects covers the Scan rejections that the type-matrix
// test does not reach. Scan is the boundary where database content becomes a
// Go value, so unparseable text and out-of-range integers must surface as
// errors rather than as a zero or a saturated amount that would later be
// written back to the database as a legitimate number.
func TestDecimalAmount_ScanRejects(t *testing.T) {
	for _, src := range []any{
		"abc",                  // a text column that does not hold a number
		[]byte("not a number"), // the same as []byte
		"1e-19",                // exceeds MaxDecimalAmountScale
		int64(math.MinInt64),   // below the coefficient range
		int64(math.MaxInt64),   // above the coefficient range
	} {
		got := NewDecimalAmount(7, 1)
		assert.Error(t, got.Scan(src), "expected error scanning %#v", src)
		assert.Equal(t, NewDecimalAmount(7, 1), got, "destination changed by failed scan of %#v", src)
	}
}

// TestDecimalAmount_ScanFloatRange pins the float64 range boundary introduced
// with the out-of-range rejection: a float8 column value just above the
// coefficient range must error instead of silently becoming +Inf, which would
// be written back as the literal "Infinity" and corrupt the column.
func TestDecimalAmount_ScanFloatRange(t *testing.T) {
	var got DecimalAmount
	require.NoError(t, got.Scan(1e17))
	assert.Equal(t, "100000000000000000", got.String())

	// maxDecimalAmountCoefficient is ~2.88e17, so 2.9e17 is the first round
	// magnitude beyond it.
	assert.Error(t, got.Scan(2.9e17))
	assert.Error(t, got.Scan(-2.9e17))

	// ±Inf and NaN are genuine float8 values and must pass through instead of
	// being reported as out of range.
	require.NoError(t, got.Scan(math.Inf(1)))
	assert.True(t, got.IsInf(1))
	require.NoError(t, got.Scan(math.Inf(-1)))
	assert.True(t, got.IsInf(-1))
}

// TestParseDecimalAmount_exponentWhitespace pins the exponent grammar to the
// one JSON and PostgreSQL actually use: marker, optional sign, digits. Padding
// around the whole literal is fine (a CSV cell or a text column may carry it),
// but a space next to the exponent digits is a typo, and a typo that silently
// parses to a number is money invented out of whitespace. "1 e3" was already
// rejected; these are the mirror-image spellings.
func TestParseDecimalAmount_exponentWhitespace(t *testing.T) {
	for _, s := range []string{"1e 3", "1e\t3", "1e  -3", "1.5e 2", "1e 2"} {
		_, err := ParseDecimalAmount(s)
		assert.Error(t, err, "expected error parsing %q", s)
	}

	// Padding around the whole number stays acceptable.
	for _, s := range []string{" 1e3 ", "\t1.5e2\n", "  -2e-2  "} {
		_, err := ParseDecimalAmount(s)
		assert.NoError(t, err, "expected %q to parse", s)
	}
}

// TestParseDecimalAmount_mantissaDecimalLimit documents the one asymmetry in the
// exponent handling: the mantissa's own decimal places are capped at
// MaxDecimalAmountScale before the exponent is applied, so a representable value
// written with a long mantissa and a positive exponent is still rejected. The
// trailing-zero direction is rescued, the leading-zero direction is not.
func TestParseDecimalAmount_mantissaDecimalLimit(t *testing.T) {
	// 10e-19 == 1e-18: the redundant trailing zero is stripped and it parses.
	a, err := ParseDecimalAmount("10e-19")
	require.NoError(t, err)
	assert.Equal(t, NewDecimalAmount(1, MaxDecimalAmountScale), a)

	// 0.0000000000000000001e1 == 1e-18 too, but the mantissa carries 19 decimal
	// places, which is rejected before the exponent is ever applied.
	_, err = ParseDecimalAmount("0.0000000000000000001e1")
	assert.Error(t, err)
}

// TestParseDecimalAmount_redundantTrailingZeros covers the exponent forms that
// arbitrary-precision decimal serializers emit. Java's BigDecimal.toString and
// friends preserve the unscaled value's trailing zeros, so the same amount
// arrives as "1000000000000000000e-18" rather than "1". Those digits are
// redundant precision, not value, and rejecting them would fail on real JSON
// payloads from services that model money with BigDecimal.
func TestParseDecimalAmount_redundantTrailingZeros(t *testing.T) {
	cases := []struct {
		str  string
		want string // exact decimal value, scale-insensitive comparison below
	}{
		{"1000000000000000000e-18", "1"},
		{"10000000000000000000e-19", "1"},
		{"100000000000000000000000e-23", "1"},
		{"1000000000000000000e-1", "100000000000000000"},
		{"8.47149059147532060E+3", "8471.4905914753206"},
		{"2.882303761517117430E+17", "288230376151711743"},
		{"28823037615171174300e-20", "0.288230376151711743"},
	}
	for _, c := range cases {
		got, err := ParseDecimalAmount(c.str)
		require.NoError(t, err, "ParseDecimalAmount(%q)", c.str)
		want, err := ParseDecimalAmount(c.want)
		require.NoError(t, err)
		// Equal compares by value across scales, which is the point here: the
		// stripped zeros must not have changed the amount.
		assert.True(t, want.Equal(got), "%q parsed to %s, want %s", c.str, got, want)
	}

	// The stripping must never touch a trailing zero that carries scale: a
	// price of 1.50 is cent-precise and must not become 1.5.
	for _, c := range []struct {
		str   string
		coeff int64
		scale int
	}{
		{"1.50", 150, 2},
		{"1.500", 1500, 3},
		{"1.0", 10, 1},
		{"100e-2", 100, 2},
		{"1000", 1000, 0},
	} {
		got, err := ParseDecimalAmount(c.str)
		require.NoError(t, err, "ParseDecimalAmount(%q)", c.str)
		assert.Equal(t, c.coeff, got.Coefficient(), "coefficient of %q", c.str)
		assert.Equal(t, c.scale, got.Scale(), "scale of %q", c.str)
	}

	// A value that no amount of stripping can rescue is still an error.
	for _, s := range []string{"28823037615171175e1", "999999999999999999", "1e18"} {
		_, err := ParseDecimalAmount(s)
		assert.Error(t, err, "expected error parsing %q", s)
	}
}

// TestParseDecimalAmount_invisibleTrailingRunes guards against the exponent form
// being stricter than the plain form about invisible characters. A BOM or a
// zero-width space on the end of a field is routine in CSV and spreadsheet
// exports, and float.ParseDetails already tolerates it, so "1e5<BOM>" must
// parse exactly like "15<BOM>" does rather than failing on the exponent.
func TestParseDecimalAmount_invisibleTrailingRunes(t *testing.T) {
	for _, invisible := range []string{"\ufeff", "\u200b"} {
		plain, err := ParseDecimalAmount("15" + invisible)
		require.NoError(t, err, "plain form with %q", invisible)
		assert.Equal(t, NewDecimalAmount(15, 0), plain)

		exp, err := ParseDecimalAmount("1.5e1" + invisible)
		require.NoError(t, err, "exponent form with %q", invisible)
		assert.True(t, plain.Equal(exp), "exponent form with %q gave %s", invisible, exp)
	}
}

// TestParseDecimalAmount_zeroKeepsMantissaScale pins that an exponent cannot
// inflate the scale of a zero. A caller validating cent amounts with
// acceptedDecimals{2} has to accept a zero written as "0.00e-30" and reject
// nothing that "0.00" would pass.
func TestParseDecimalAmount_zeroKeepsMantissaScale(t *testing.T) {
	for _, c := range []struct {
		str   string
		scale int
	}{
		{"0", 0},
		{"0e-1000", 0},
		{"0e1000", 0},
		{"-0e-1000", 0},
		{"0.00", 2},
		{"0.00e-1000", 2},
		{"0.00e5", 2},
	} {
		got, err := ParseDecimalAmount(c.str)
		require.NoError(t, err, "ParseDecimalAmount(%q)", c.str)
		assert.True(t, got.IsZero(), "%q should be zero", c.str)
		assert.Equal(t, c.scale, got.Scale(), "scale of %q", c.str)
	}

	// acceptedDecimals therefore behaves the same for every spelling of zero.
	_, err := ParseDecimalAmount("0.00e-30", 2)
	assert.NoError(t, err)
	_, err = ParseDecimalAmount("0e-30", 0)
	assert.NoError(t, err)
}

// TestDecimalAmount_DividedByNegativeZeroRate protects the IEEE 754 sign of
// a division by a negative zero rate, like float64 division, because the
// decimal zero of the exact path has no sign.
func TestDecimalAmount_DividedByNegativeZeroRate(t *testing.T) {
	q := NewDecimalAmount(100, 0).DividedByRate(Rate(math.Copysign(0, -1)))
	assert.True(t, q.IsInf(-1), "1 / -0 = %s, want -Inf", q)
	q = NewDecimalAmount(100, 0).DividedByRate(0)
	assert.True(t, q.IsInf(1), "1 / 0 = %s, want +Inf", q)
}

func BenchmarkDecimalAmount_MultipliedByRate(b *testing.B) {
	i := 0
	for b.Loop() {
		benchCents[i%len(benchCents)].DecimalAmount().MultipliedByRate(benchRates[i%len(benchRates)])
		i++
	}
}

func BenchmarkDecimalAmount_DividedByRate(b *testing.B) {
	i := 0
	for b.Loop() {
		benchCents[i%len(benchCents)].DecimalAmount().DividedByRate(benchRates[i%len(benchRates)])
		i++
	}
}

func BenchmarkDecimalAmount_Percentage(b *testing.B) {
	i := 0
	for b.Loop() {
		benchCents[i%len(benchCents)].DecimalAmount().Percentage(benchPercents[i%len(benchPercents)])
		i++
	}
}

// TestDecimalAmount_MarshalXMLAttr protects against a panic: encoding/xml calls the value
// receiver MarshalText through a nil *DecimalAmount attribute field. MarshalXMLAttr
// leaves the attribute out instead and writes a non-nil one like MarshalText.
func TestDecimalAmount_MarshalXMLAttr(t *testing.T) {
	xmlattrtest.NilPointer(t, DecimalAmount{}, NewDecimalAmount(-123456, 2))
}

func TestDecimalAmountFrom_AllConvertibleTypes(t *testing.T) {
	assert.Equal(t, NewDecimalAmount(-42, 0), DecimalAmountFrom(int(-42)))
	assert.Equal(t, NewDecimalAmount(-8, 0), DecimalAmountFrom(int8(-8)))
	assert.Equal(t, NewDecimalAmount(-16, 0), DecimalAmountFrom(int16(-16)))
	assert.Equal(t, NewDecimalAmount(-32, 0), DecimalAmountFrom(int32(-32)))
	assert.Equal(t, NewDecimalAmount(-64, 0), DecimalAmountFrom(int64(-64)))
	assert.Equal(t, NewDecimalAmount(42, 0), DecimalAmountFrom(uint(42)))
	assert.Equal(t, NewDecimalAmount(8, 0), DecimalAmountFrom(uint8(8)))
	assert.Equal(t, NewDecimalAmount(16, 0), DecimalAmountFrom(uint16(16)))
	assert.Equal(t, NewDecimalAmount(32, 0), DecimalAmountFrom(uint32(32)))
	assert.Equal(t, NewDecimalAmount(64, 0), DecimalAmountFrom(uint64(64)))
	assert.True(t, DecimalAmountFrom(uint64(math.MaxUint64)).IsInf(1))
	assert.Equal(t, "1.5", DecimalAmountFrom(float32(1.5)).String())
	assert.Equal(t, "2.25", DecimalAmountFrom(float64(2.25)).String())
	assert.Equal(t, "3.5", DecimalAmountFrom(Amount(3.5)).String())
	assert.Equal(t, "0.19", DecimalAmountFrom(Rate(0.19)).String())
}

func TestParseDecimalAmount_IntegerOverflow(t *testing.T) {
	// A 19-digit integer with no trailing zeros overflows int64 in strconv.ParseInt.
	type customString string
	_, err := ParseDecimalAmount("9999999999999999999")
	assert.ErrorContains(t, err, "too large")
	_, err = ParseDecimalAmount(customString("9999999999999999999"))
	assert.ErrorContains(t, err, "too large")
}

func TestDecimalAmount_EdgeCases(t *testing.T) {
	// CentAmount overflows when scaled to cents past MaxCentAmount.
	huge := NewDecimalAmount(maxDecimalAmountCoefficient, 0)
	_, err := huge.CentAmount(RoundHalfAwayFromZero)
	assert.ErrorContains(t, err, "overflows")

	// RoundToDecimals panics outside [0, MaxDecimalAmountScale] and overflows to ±Inf on padding.
	assert.Panics(t, func() { NewDecimalAmount(1, 0).RoundToDecimals(-1, RoundHalfAwayFromZero) })
	assert.Panics(t, func() { NewDecimalAmount(1, 0).RoundToDecimals(MaxDecimalAmountScale+1, RoundHalfAwayFromZero) })
	assert.True(t, huge.RoundToDecimals(MaxDecimalAmountScale, RoundHalfAwayFromZero).IsInf(1))
	assert.True(t, huge.Neg().RoundToDecimals(MaxDecimalAmountScale, RoundHalfAwayFromZero).IsInf(-1))

	// FormatSep and Format handle non-finite values with space and %q verbs.
	assert.Equal(t, "NaN", DecimalAmountNaN().FormatSep(',', '.'))
	assert.Equal(t, "Inf", DecimalAmountInf(1).FormatSep(',', '.'))
	assert.Equal(t, " Inf", fmt.Sprintf("% f", DecimalAmountInf(1)))
	assert.Equal(t, `"NaN"`, fmt.Sprintf("%q", DecimalAmountNaN()))
	assert.Equal(t, `"Inf"`, fmt.Sprintf("%q", DecimalAmountInf(1)))

	// UnmarshalText returns an error and preserves the receiver on invalid input.
	a := NewDecimalAmount(123, 2)
	assert.Error(t, a.UnmarshalText([]byte("not-a-number")))
	assert.Equal(t, NewDecimalAmount(123, 2), a)
}
