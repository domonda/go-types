# go-types

[![Go Reference](https://pkg.go.dev/badge/github.com/domonda/go-types.svg)](https://pkg.go.dev/github.com/domonda/go-types) [![Go Report Card](https://goreportcard.com/badge/github.com/domonda/go-types)](https://goreportcard.com/report/github.com/domonda/go-types) [![Go](https://github.com/domonda/go-types/actions/workflows/go.yml/badge.svg)](https://github.com/domonda/go-types/actions/workflows/go.yml) [![Go version](https://img.shields.io/github/go-mod/go-version/domonda/go-types)](https://github.com/domonda/go-types) [![license](https://img.shields.io/badge/license-MIT-red.svg?style=flat)](https://github.com/domonda/go-types/blob/master/LICENSE)

Go types for the data that business documents are made of: money amounts and
currencies, dates, IBANs and BICs, VAT IDs, country and language codes, email
addresses and messages, and UUIDs. Each type parses the many ways people and
other systems write a value, normalizes it to one canonical form, validates
it, and round-trips through `database/sql`, `encoding/json`, and
`encoding/xml`. Optional values have `Nullable` variants that map to SQL `NULL`
and JSON `null`.

```
go get github.com/domonda/go-types
```

Requires Go 1.26 or later.

## Quick start

```go
package main

import (
	"fmt"

	"github.com/domonda/go-types/bank"
	"github.com/domonda/go-types/date"
	"github.com/domonda/go-types/language"
	"github.com/domonda/go-types/money"
	"github.com/domonda/go-types/vat"
)

func main() {
	// Normalize identifiers as they appear on invoices
	vatID, err := vat.ID("atu 1022 3006").Normalized()
	fmt.Println(vatID, err)

	iban, err := bank.IBAN("DE89 3704 0044 0532 0130 00").Normalized()
	fmt.Println(iban, err)

	// Dots are day first, slashes month first unless a language hint says otherwise
	d, err := date.Normalize("05.06.2024")
	fmt.Println(d, err)
	d, err = date.Normalize("05/06/2024", language.EN)
	fmt.Println(d, err)

	// Exact money amounts with locale-aware parsing
	amount, err := money.ParseDecimalAmount("1.234,50")
	fmt.Println(amount, err)
	currency, err := money.Currency("€").Normalized()
	fmt.Println(currency, err)

	// Integer cents split without losing or inventing a cent
	fmt.Println(money.CentAmount(1000).SplitEqually(3))

	// Output:
	// ATU10223006 <nil>
	// DE89370400440532013000 <nil>
	// 2024-06-05 <nil>
	// 2024-05-06 <nil>
	// 1234.50 <nil>
	// EUR <nil>
	// [3.33 3.33 3.34]
}
```

New here? The [tutorial](docs/tutorial-invoice-record.md) builds an invoice
record from raw strings to validated JSON and SQL values step by step.

## Packages

| Package                                           | What it gives you                                  |
|---------------------------------------------------|----------------------------------------------------|
| [`types`](docs/reference-types.md) (root)         | `Set[T]`, the `Validator`/`Validatable` interfaces with `Validate` and `DeepValidate`, `Normalizable`, `LenString`, `KeyMutex`, `Finder`, pointer and iterator helpers |
| [`account`](account/)                             | Alphanumeric account numbers with SQL, JSON and XML support |
| [`bank`](bank/)                                   | IBAN and BIC validation and normalization, finders for document text, CAMT.053 XML structs |
| [`charset`](charset/)                             | BOM detection, UTF-16 and UTF-32, legacy charsets by IANA or MIME label |
| [`country`](country/)                             | ISO 3166-1 alpha-2 country codes, alternative spellings, EU membership |
| [`date`](date/)                                   | ISO 8601 `Date`, `YearMonth`, `YearQuarter`, lenient locale-aware parsing, period ranges |
| [`email`](email/)                                 | Lenient address parsing, address lists and sets, MIME and TNEF message parsing and building |
| [`float`](float/)                                 | Locale-aware float parsing and formatting, decimal rounding, a JSON-tolerant float |
| [`language`](language/)                           | ISO 639-1 language codes from BCP 47, ISO 639-2/3 and locale identifiers |
| [`mapset`](mapset/)                               | Set algebra on `map[K]struct{}` and `map[K]bool`, mirroring the proposed `container/mapset` |
| [`money`](money/)                                 | `Amount` (float64), `CentAmount` (int64 cents), `DecimalAmount` (exact fixed-point), ISO 4217 currencies, rates |
| [`notnull`](notnull/)                             | Never-null SQL/JSON wrappers: nil slices become `'{}'` and `[]` |
| [`nullable`](nullable/)                           | Nullable wrappers that map the zero value to SQL `NULL` and JSON `null`, generic `Type[T]` |
| [`queue`](queue/)                                 | Unbounded goroutine-safe FIFO queue consumed through a channel |
| [`set`](set/)                                     | Helpers for `map[T]struct{}` sets (prefer `mapset` for new code) |
| [`strfmt`](strfmt/)                               | Reflection-driven scanning and formatting of values with locale presets |
| [`strutil`](strutil/)                             | Trimming, rune filtering, transliteration, file names, domain extraction, `StringSet` |
| [`strutil/stringfrom`](strutil/stringfrom/)       | Render pointers and optional values as strings with a text for nil |
| [`uu`](uu/)                                       | UUID `ID`, `NullableID`, `IDSlice`, `IDSet`, v7 by default, context-injectable generation |
| [`vat`](vat/)                                     | European VAT IDs with per-country format and checksum validation |

Every package README is the complete reference for its package: all exported
types and functions, how each value is written to and read from SQL and JSON,
the gotchas, and runnable examples. The same API is on
[pkg.go.dev](https://pkg.go.dev/github.com/domonda/go-types).

## Documentation

The [docs index](docs/README.md) lists everything. By what you need:

- **Learn the library:** [Tutorial: an invoice record](docs/tutorial-invoice-record.md)
- **Get a task done:**
  - [How to validate structs](docs/howto-validate-structs.md)
  - [How to store optional values in SQL and JSON](docs/howto-store-optional-values.md)
  - [How to extract IBANs, VAT IDs, dates and amounts from text](docs/howto-extract-identifiers-from-text.md)
  - [How to scan and format table rows](docs/howto-scan-and-format-table-rows.md)
  - [How to add a country, language or currency code](docs/howto-add-an-enum-code.md)
  - [How to use deterministic IDs in tests](docs/howto-deterministic-ids-in-tests.md)
- **Understand the design:**
  - [Null conventions: `X` and `NullableX`](docs/explanation-null-conventions.md)
  - [Validation and normalization](docs/explanation-validation-and-normalization.md)
  - [Money types and rounding](docs/explanation-money-types-and-rounding.md)
  - [Lenient parsing of numbers and dates](docs/explanation-lenient-parsing.md)
  - [Sets: `types.Set`, `set` and `mapset`](docs/explanation-sets.md)
- **Look something up:** the package READMEs in the table above.

## Conventions shared by all packages

- **Nullability:** Identifier types like `country.Code`, `vat.ID`, `bank.IBAN`,
  and `uu.ID` have an invalid zero value, and their `NullableX` variant uses
  that zero value as SQL `NULL` and JSON `null`. Numeric types like
  `money.Amount`, where zero is a valid value, use the generic
  `nullable.Type[T]` instead. See
  [null conventions](docs/explanation-null-conventions.md).
- **Validation vs. normalization:** `Valid() bool` and `Validate() error`
  accept any input that `Normalized()` accepts, so `country.Code("de").Valid()`
  and `vat.ID("atu 1022 3006").Valid()` are both true. `ValidAndNormalized()`
  reports whether a value is already in canonical form. See
  [validation and normalization](docs/explanation-validation-and-normalization.md).
- **Reading and writing:** SQL, JSON, XML, and text codecs only clean up
  values—trimming whitespace and uppercasing types written in uppercase—rather
  than normalizing them, and `Value()` writes invalid values back without
  failing (`date.Date` and `date.NullableDate` on SQL are the main exception).
  `fmt` always prints the stored value. See
  [Reading and writing values](#reading-and-writing-values) and the
  Serialization section of each package README.
- **Struct validation:** `types.Validate` and `types.DeepValidate` work with
  any type that implements `Validate() error` or `Valid() bool`, including your
  own.

## Reading and writing values

SQL, JSON, XML, and text codecs do not rewrite values into their canonical
form. Instead, they apply lightweight cleanup and preserve invalid values so a
single bad record does not break a query or decode:

- **Trim and uppercase:** `bank.IBAN`, `bank.BIC`, `vat.ID`, `money.Currency`,
  and `date.YearQuarter` (plus their `Nullable` variants).
- **Trim only:** `country.Code`, `language.Code`, `email.Address`,
  `email.AddressList`, and `date.YearMonth` (plus their `Nullable` variants), so
  `"Deutschland"` stays `"Deutschland"` and `"EN"` stays `"EN"`.
- **Exceptions:**
  - `date.Date` and `date.NullableDate` fully normalize on SQL `Scan` and
    `Value` because a database date column is not free text; a `time.Time` from
    the driver is converted with `OfTime` (already `YYYY-MM-DD`). Across SQL,
    JSON, XML, `MarshalText`, and `ScanString(s, false)` (plus
    `NullableDate.ScanString(s, true)`), zero dates such as `0001-01-01`,
    `0000-00-00`, and `01.01.0001` are treated as blank/null; `Date.ScanString(s, true)`
    rejects zero dates with an error.
  - `uu.ID` and `uu.NullableID` are stored as 16-byte binary values and always
    round-trip in canonical UUID form.
  - When writing `email.Address`, `email.NullableAddress`, or `email.AddressList`
    (`Value`/`MarshalJSON`/`MarshalText`), `email.NullableAddressList.Value`, or
    `email.AddressSet` (`Value`/`MarshalText`), values containing unsafe control
    characters (other than `\t`), bidi overrides/isolates, or invalid UTF-8 are
    normalized—or have those runes stripped if invalid.

An invalid value is written back after cleanup rather than rejected by `Value`.
Call `Normalized()` (or `ScanString(s, true)`) when you need the canonical form.
Printing with `fmt` or `String()` always shows the value as stored.

### Methods per format

| Format                    | Read                               | Write                           |
|---------------------------|------------------------------------|---------------------------------|
| SQL (`database/sql`)      | `Scan`                             | `Value`                         |
| JSON (`encoding/json`)    | `UnmarshalJSON`                    | `MarshalJSON`                   |
| XML (`encoding/xml`)      | `UnmarshalXML`, `UnmarshalXMLAttr` | `MarshalText`, `MarshalXMLAttr` |
| Text (`strfmt` and CSV)   | `ScanString`                       | `MarshalText`                   |
| JSON object keys of a map | as given                           | as given                        |
| `fmt`, templates, logs    | —                                  | as stored                       |

### Reading

The table below uses `country.Code` and `country.NullableCode` as an example of
a trim-only type. For uppercasing types (`bank.IBAN`, `bank.BIC`, `vat.ID`,
`money.Currency`, `date.YearQuarter`), `" de "` is also uppercased to `"DE"`.

| Input                    | `Scan`, JSON, XML, `ScanString(s, false)` | `ScanString(s, true)`               |
|--------------------------|-------------------------------------------|-------------------------------------|
| `"DE"`                   | `"DE"`                                    | `"DE"`                              |
| `" de "`                 | `"de"`                                    | `"DE"`                              |
| `"Deutschland"`          | `"Deutschland"`                           | `"DE"`                              |
| `"XX"`                   | `"XX"` (no error)                         | error                               |
| `""`, `"  "`             | `""`                                      | `Code`: error, `NullableCode`: null |
| SQL `NULL`               | `""`                                      | —                                   |
| JSON `null`              | `Code`: unchanged, `NullableCode`: `""`   | —                                   |
| JSON number, SQL integer | error                                     | —                                   |

For `date.Date` and `date.NullableDate`, SQL `Scan` and `Value` normalize text
to `YYYY-MM-DD`, and SQL, JSON, XML, `MarshalText`, and `ScanString(s, false)`
(plus `NullableDate.ScanString(s, true)`) treat zero dates (`0001-01-01`,
`0000-00-00`, `01.01.0001`, etc.) as blank (`""` / `Null`); `Date.ScanString(s, true)`
rejects them with an error. A `time.Time` from a SQL driver is converted with
`OfTime`, with the zero `time.Time` stored as `""`. `date.YearMonth` and
`date.YearQuarter` likewise convert a `time.Time` from SQL to its month or
quarter, but keep zero period strings such as `"0001-01"` or `"0001-Q1"` as
text.

Reading never fails solely because a text value is invalid: the cleaned-up text
is kept so one bad row does not abort an entire query or JSON decode, and
`types.DeepValidate` can report every invalid field with its path.

### Writing

Using `country.Code` and `country.NullableCode` (trim-only) again:

| Value in Go             | `Value` (SQL) | `MarshalJSON`                        | `MarshalText`, XML | `fmt`, `String` |
|-------------------------|---------------|--------------------------------------|--------------------|-----------------|
| `"DE"`                  | `"DE"`        | `"DE"`                               | `DE`               | `DE`            |
| `"de"` (converted in Go)| `"de"`        | `"de"`                               | `de`               | `de`            |
| `"XX"`                  | `"XX"`        | `"XX"`                               | `XX`               | `XX`            |
| `""`                    | `NULL`        | `Code`: `""`, `NullableCode`: `null` | empty              | empty           |

`fmt`, templates, and `String()` show the value as stored; `Normalized()` is
never applied implicitly during reading, writing, or formatting.

XML writes `<country>DE</country>` for elements and `country="DE"` for
attributes. A nil `*country.Code` attribute field is omitted with or without
`omitempty`. However, a nil pointer `,chardata` field makes `encoding/xml` panic
(just like a nil `*time.Time`), because `encoding/xml` calls `MarshalText`
through the nil pointer without a hook to skip it; use a non-pointer value for
`,chardata` fields.

### Differences between types

| Types                                              | Difference                                         |
|----------------------------------------------------|----------------------------------------------------|
| `country.Code`, `money.Currency`, `language.Code`  | `String()` is generated by `go-enum` and returns the stored value. |
| `date.YearMonth`, `date.YearQuarter` (and nullable) | `String()` returns the stored value.               |
| `vat.ID`, `bank.IBAN`, `bank.BIC`, `date.Date`, `email.Address` | No `String()` method; `fmt` prints the stored underlying string. |
| `NullableX` variants                               | Blank/whitespace is null; `StringOr(alt)` returns `alt` only for null; where implemented, `ScanString` also reads `NULL`, `null`, and `nil` as null. |
| `language.Code`                                    | No nullable variant; `""` (`language.Null`) represents SQL `NULL`. |
| `email.AddressList`, `email.NullableAddressList`   | The list string is trimmed without parsing or lowercasing addresses, and `Value` does not reject an invalid list (unsafe control/bidi/invalid-UTF-8 runes are normalized or stripped on `AddressList` writes and `NullableAddressList.Value`). Normalize explicitly with `Normalized()`. |
| `email.AddressSet`, `types.Set[T]`                 | Keys stay as stored, so `{"a@x.com", "A@x.com"}` and padded keys remain distinct. `AddressSet` writes a PostgreSQL `text[]` array in SQL, a sorted JSON array, and a comma-separated list in text/XML (`MarshalText` rejects a key that would not round-trip as one entry). Normalize with `Normalized()` or `NormalizedAddressList()`. |
| `email` collections (`Scan` / `UnmarshalJSON`)     | Accept a PostgreSQL array, a JSON array, a JSON object (using keys), a JSON string, or a plain address list. |
| `money.CurrencyAmount`, `money.CurrencyDecimalAmount` | Currency is trimmed and uppercased in `Value` and JSON, and shown as stored in `String()`. |
| `notnull.TrimmedString`, `nullable.TrimmedString`  | Trimmed on read and in `String()`.                 |
| `notnull.TrimmedString`, `nullable.TrimmedString`, `account.Number`, `account.NullableNumber`, `email.NullableAddressList` | Implement `UnmarshalText`, so `encoding/json` trims map keys of these types (`" a"` and `"a"` merge into one key). |

Sets write their elements as given because normalizing could merge distinct
keys, causing a set to round-trip with fewer elements. For the same reason,
JSON map keys of normalizing types (`map[country.Code]V`, etc.) are read and
written as given. Those types deliberately omit `UnmarshalText`, because
`encoding/json` decodes map keys via `UnmarshalText` when present (otherwise
decoding string-backed map keys directly without calling `UnmarshalJSON`).
Trimming types and `account.Number` keep `UnmarshalText` because trimming is
their core purpose and decoders like `flag.TextVar` expect it.

## Design decisions

These rules decide how every type behaves, and how an inconsistency between
types gets resolved. Types that don't follow a rule yet are tracked in
[TODOS.md](TODOS.md).

- **Be generous in accepting input, and do not rewrite stored data.**
  `Normalized()` and `Validate()` accept every common spelling:
  `country.Code("de")`, `vat.ID("atu 1022 3006")` and `money.Currency("€")`
  are valid input. Reading and writing do not apply that canonical form.
  They only trim, and uppercase where the type is written in upper case, so
  a value already in the database is not replaced by a stricter spelling.
  `date.Date` on SQL is the exception, and `uu.ID` stays fully canonical.
  Call `Normalized()` when a comparison or a map key needs the canonical
  form. The email types have an extra `ASCII()` for message headers.
- **Show what is stored.** `fmt`, templates and `String` print a value as it
  is stored, never normalized, so a log can't show a non-canonical or invalid
  value as if it were the canonical one.
- **Collections keep their elements as given.** `types.Set` and
  `email.AddressSet` read and write their keys as stored, because
  normalizing could merge two elements, and a set would read back with fewer
  elements than it was written with. An address list trims the list string
  and does not parse or lowercase the addresses. `Value` does not reject an
  invalid list. Normalizing them is an explicit call.
- **Empty input is null.** For a nullable type, an empty or whitespace-only
  string from SQL, JSON or text is null, because an empty CSV cell or text
  column means "no value". A non-nullable type reads it as its empty value,
  which is invalid, and writes that as SQL `NULL`, so a `NOT NULL` column
  rejects it.
- **Fail loudly instead of guessing.** Input that contradicts itself, or whose
  meaning depends on something the package can't know, is an error instead of
  a silently wrong value. A number with an ordinal suffix is never read as the
  month, so `"13 1st 2024"` is an error, and `strfmt` rejects a time zone
  abbreviation whose offset is unknown on the machine instead of reading the
  time as UTC. A documented default is no guess: an ambiguous date like
  `05.06.2024` is day first with dots, and `05/06/2024` is month first with
  slashes unless a language hint says otherwise.
- **Errors are created with
  [`github.com/domonda/go-errs`](https://github.com/domonda/go-errs)**
  (`errs.New`, `errs.Errorf`) instead of `errors.New` and `fmt.Errorf`.

## Development

```
go test ./...          # all tests
./run-go-enum.sh       # regenerate Enums()/EnumStrings() after adding a code
./run-gosec.sh         # static security analysis
```

`go-enum` and `gosec` are pinned as tool dependencies in `tools/go.mod`, so the
main module does not depend on them. CI builds, vets, checks that the
generated enum methods are up to date and runs the tests with the race
detector on every pull request.

## Status

Pre-release versions (`v1.0.0-beta.x`) are tagged on the way to `v1.0.0`.
[CHANGELOG.md](CHANGELOG.md) lists every change, including breaking ones, and
[TODOS.md](TODOS.md) tracks what remains before `v1.0.0`.

## License

MIT, see [LICENSE](LICENSE). The `uu` package is derived from
[github.com/satori/go.uuid](https://github.com/satori/go.uuid).
