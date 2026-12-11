package notnull

import (
	"github.com/domonda/go-types/internal"
	"github.com/domonda/go-types/strutil"
)

// SplitArray splits a PostgreSQL or JSON array literal into its top level elements.
// Array elements that are quoted strings will not be unquoted,
// use SplitArrayValues to get the values of quoted string elements.
// Returns a non nil empty slice in case of an empty array ("{}" or "[]")
// or when passing "null" or "NULL" as array.
//
// SQL array input uses the PostgreSQL array text format ({"a","b"}), see
// https://www.postgresql.org/docs/current/arrays.html, understood by
// PostgreSQL and array-compatible databases such as CockroachDB and
// YugabyteDB. JSON array input uses bracket syntax (["a","b"]).
//
// An unquoted NULL element of a PostgreSQL array (null in a JSON array)
// is returned as the unquoted string "NULL" ("null").
//
// A trailing comma announces an element that is not there and yields an
// empty string as last element. PostgreSQL rejects such a literal, this
// parser reports the announced element instead of dropping it silently.
func SplitArray[S ~string](array S) ([]string, error) {
	s, err := internal.SplitArray(string(array))
	if err != nil {
		return nil, err
	}
	if s == nil {
		s = []string{}
	}
	return s, nil
}

// SplitArrayValues splits a PostgreSQL or JSON array literal into its top level
// elements like SplitArray and returns the value of every element that is a
// double quoted string with the quotes removed and the escape sequences
// of the parsed array syntax undone.
// Returns a non nil empty slice in case of an empty array ("{}" or "[]")
// or when passing "null" or "NULL" as array.
//
// SQL array input uses the PostgreSQL array text format ({"a","b"}), see
// https://www.postgresql.org/docs/current/arrays.html, understood by
// PostgreSQL and array-compatible databases such as CockroachDB and
// YugabyteDB. JSON array input uses bracket syntax (["a","b"]).
//
// A backslash escapes the following character in a PostgreSQL array
// element whether it is quoted or not, so every element of a PostgreSQL array
// is unescaped. In a JSON array only double quoted strings are, every
// other element, like the objects of a JSON array of objects, is
// returned unchanged.
//
// An unquoted NULL element of a PostgreSQL array (null in a JSON array) is
// returned as the string "NULL" ("null") and is indistinguishable from a
// quoted "NULL" ("null") string element. Use SplitArray to tell them
// apart, its elements correspond by index and a quoted element still has
// its quotes there.
//
// Returns an error for a quoted element of a JSON array that is not a
// valid JSON string, like one with an invalid escape sequence.
func SplitArrayValues[S ~string](array S) ([]string, error) {
	s, err := internal.SplitArrayValues(string(array))
	if err != nil {
		return nil, err
	}
	if s == nil {
		s = []string{}
	}
	return s, nil
}

// SQLArrayLiteral joins the passed strings as a PostgreSQL array literal.
// Both a nil and an empty slice produce the empty array literal {}
// (use nullable.SQLArrayLiteral if a nil slice should produce NULL).
//
// The result uses the PostgreSQL array text format ({"a","b"}), see
// https://www.postgresql.org/docs/current/arrays.html. That format is
// understood by PostgreSQL and array-compatible databases such as
// CockroachDB and YugabyteDB; databases without a native array type
// (MySQL, MariaDB, SQLite, SQL Server, Oracle) are not supported.
func SQLArrayLiteral[S ~string](s []S) string {
	if len(s) == 0 {
		return `{}`
	}
	return internal.SQLArrayLiteral(strutil.ConvertSlice[string](s))
}
