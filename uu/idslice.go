package uu

import (
	"bytes"
	"database/sql/driver"
	"encoding/xml"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unsafe"

	"github.com/domonda/go-types/internal"
	"github.com/domonda/go-types/strutil"
)

// IDSlice is a slice of uu.IDs.
// It is a []ID underneath.
// Implements the database/sql.Scanner and database/sql/driver.Valuer interfaces
// and the encoding/json.Marshaler and Unmarshaler interfaces
// with the nil slice value used as SQL NULL and JSON null.
//
// Value and Scan use the PostgreSQL array text format ({"id1","id2"}),
// see https://www.postgresql.org/docs/current/arrays.html. That format
// is understood by PostgreSQL and array-compatible databases such as
// CockroachDB and YugabyteDB; databases without a native array type
// (MySQL, MariaDB, SQLite, SQL Server, Oracle) are not supported.
type IDSlice []ID

// IDSliceFromString parses a string created with IDSlice.String()
func IDSliceFromString[S ~string](str S) (IDSlice, error) {
	s := string(str)
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		s = s[1 : len(s)-1]
	} else if s == "null" || s == "NULL" {
		return nil, nil
	}
	if s == "" {
		return nil, nil
	}
	strs := strings.Split(s, ",")
	for i, elem := range strs {
		strs[i] = strutil.TrimSpace(elem)
	}
	return IDSliceFromStrings(strs)
}

// IDSliceFromStrings parses an IDSlice from strings
func IDSliceFromStrings[S ~string](strs []S) (IDSlice, error) {
	if len(strs) == 0 {
		return nil, nil
	}
	s := make(IDSlice, len(strs))
	for i, str := range strutil.ConvertSlice[string](strs) {
		var err error
		s[i], err = IDFromString(str)
		if err != nil {
			return nil, err
		}
	}
	return s, nil
}

// IDSliceMustFromStrings parses an IDSlice from strings
// and panics in case of an error.
func IDSliceMustFromStrings[S ~string](strs ...S) IDSlice {
	s, err := IDSliceFromStrings(strs)
	if err != nil {
		panic(err)
	}
	return s
}

// IDSliceMust converts the passed values to an IDSlice
// or panics if that's not possible or an ID is not valid.
// Returns nil if zero values are passed.
func IDSliceMust[T IDSource](vals ...T) IDSlice {
	if len(vals) == 0 {
		return nil
	}
	s := make(IDSlice, len(vals))
	for i, val := range vals {
		s[i] = IDMust(val)
	}
	return s
}

// AsSet returns the IDs of the slice as a IDSet.
func (s IDSlice) AsSet() IDSet {
	set := make(IDSet, len(s))
	set.InsertAll(slices.Values(s))
	return set
}

// AsSlice returns s unchanged to implement the IDs interface.
func (s IDSlice) AsSlice() IDSlice {
	return s
}

// Raw returns the underlying slice of [16]byte IDs.
// The returned slice is not a copy but a pointer to the original slice.
// The returned slice is not thread safe and should not be modified.
func (s IDSlice) Raw() [][16]byte {
	return *(*[][16]byte)(unsafe.Pointer(&s)) //#nosec G103 -- unsafe OK
}

// ForEach calls the passed function for each ID.
// Any error from the callback function is returned
// by ForEach immediatly.
// Returning a sentinel error is a way to stop the loop
// with a known cause that might not be a real error.
func (s IDSlice) ForEach(callback func(ID) error) error {
	for _, id := range s {
		err := callback(id)
		if err != nil {
			return err
		}
	}
	return nil
}

// String implements the fmt.Stringer interface.
func (s IDSlice) String() string {
	return "[" + strings.Join(s.Strings(), ",") + "]"
}

// PrettyString implements the pretty.Stringer interface
// using IDSlice.String().
func (s IDSlice) PrettyString() string {
	return s.String()
}

// Strings returns a slice with all IDs converted to strings
func (s IDSlice) Strings() []string {
	if len(s) == 0 {
		return nil
	}
	ss := make([]string, len(s))
	for i, id := range s {
		ss[i] = id.String()
	}
	return ss
}

// Sort the slice in place.
func (s IDSlice) Sort() {
	sort.Sort(s)
}

// SortedClone returns a sorted clone of the slice.
func (s IDSlice) SortedClone() IDSlice {
	c := s.Clone()
	c.Sort()
	return c
}

// Len is the number of elements in the collection.
// One of the methods to implement sort.Interface.
func (s IDSlice) Len() int { return len(s) }

// Less reports whether the element with
// index i should sort before the element with index j.
// One of the methods to implement sort.Interface.
func (s IDSlice) Less(i, j int) bool { return s[i].Less(s[j]) }

// Swap swaps the elements with indexes i and j.
// One of the methods to implement sort.Interface.
func (s IDSlice) Swap(i, j int) { s[i], s[j] = s[j], s[i] }

// IndexOf returns the index of the first occurrence of id
// in the slice, or -1 if id was not found.
func (s IDSlice) IndexOf(id ID) int {
	for i, curr := range s {
		if curr == id {
			return i
		}
	}
	return -1
}

// Contains reports whether id is present in the slice.
func (s IDSlice) Contains(id ID) bool {
	return slices.Contains(s, id)
}

// ContainsAny reports whether any ID in other is also present in s.
func (s IDSlice) ContainsAny(other IDSlice) bool {
	for _, curr := range s {
		if slices.Contains(other, curr) {
			return true
		}
	}
	return false
}

// Equal reports whether s and other contain the same IDs in the same order.
func (s IDSlice) Equal(other IDSlice) bool {
	if len(s) != len(other) {
		return false
	}
	for i := range s {
		if s[i] != other[i] {
			return false
		}
	}
	return true
}

// ContainsAnyFromSet reports whether any ID in s is present in set.
func (s IDSlice) ContainsAnyFromSet(set IDSet) bool {
	return slices.ContainsFunc(s, set.Contains)
}

// RemoveFirst removes the first occurrence of id from the slice
// and returns its index or -1 if id was not found in the slice.
func (s *IDSlice) RemoveFirst(id ID) int {
	index := s.IndexOf(id)
	if index != -1 {
		s.RemoveAt(index)
	}
	return index
}

// RemoveAll removes the all occurrences of id from the slice
// and returns the count of removals.
func (s *IDSlice) RemoveAll(id ID) (count int) {
	for i := 0; i < len(*s); i++ {
		if (*s)[i] == id {
			*s = append((*s)[:i], (*s)[i+1:]...)
			count++
			i--
		}
	}
	return count
}

// RemoveAt removes the slice element at the given index.
// Will panic if the index is out of range.
func (s *IDSlice) RemoveAt(index int) {
	*s = append((*s)[:index], (*s)[index+1:]...)
}

// Clone returns a copy of the slice.
func (s IDSlice) Clone() IDSlice {
	if s == nil {
		return nil
	}
	clone := make(IDSlice, len(s))
	copy(clone, s)
	return clone
}

// MarshalText implements the encoding.TextMarshaler interface
func (s IDSlice) MarshalText() (text []byte, err error) {
	return []byte(s.String()), nil
}

// MarshalXMLAttr implements encoding/xml.MarshalerAttr by writing the
// text of MarshalText, and no attribute for a nil pointer, because
// encoding/xml calls MarshalText through a nil pointer attribute field
// and panics.
func (s *IDSlice) MarshalXMLAttr(name xml.Name) (xml.Attr, error) {
	return internal.MarshalXMLAttrText(s, name)
}

// UnmarshalText implements the encoding.TextUnmarshaler interface
// by calling IDSliceFromString.
func (s *IDSlice) UnmarshalText(text []byte) error {
	parsed, err := IDSliceFromString(string(text))
	if err != nil {
		return err
	}
	*s = parsed
	return nil
}

// Scan implements the database/sql.Scanner interface
// with the nil slice value used as SQL NULL.
// SQL NULL and an empty source value set *s = nil,
// the empty array "{}" sets an empty non-nil slice.
// A new slice is assigned to *s, so it can be used
// with an uninitialized IDSlice variable.
func (s *IDSlice) Scan(value any) (err error) {
	switch x := value.(type) {
	case string:
		return s.scanBytes([]byte(x))

	case []byte:
		return s.scanBytes(x)

	case nil:
		*s = nil
		return nil
	}

	return fmt.Errorf("can't scan value '%#v' of type %T as uu.IDSlice", value, value)
}

func (s *IDSlice) scanBytes(src []byte) (err error) {
	if len(src) == 0 {
		*s = nil
		return nil
	}

	if len(src) < 2 || src[0] != '{' || src[len(src)-1] != '}' {
		return fmt.Errorf("can't parse %q as uu.IDSlice", string(src))
	}

	ids := make(IDSlice, 0)

	if len(src) > 2 {
		elements := bytes.SplitSeq(src[1:len(src)-1], []byte{','})
		for elem := range elements {
			var id ID
			err := id.UnmarshalText(bytes.Trim(elem, `'"`))
			if err != nil {
				return err
			}
			ids = append(ids, id)
		}
	}

	*s = ids
	return nil
}

// Value implements the driver database/sql/driver.Valuer interface
// with the nil slice value used as SQL NULL
// and an empty non-nil slice as the empty array "{}".
func (s IDSlice) Value() (driver.Value, error) {
	if s == nil {
		return nil, nil
	}
	l := len(s)
	if l == 0 {
		return "{}", nil
	}

	b := strings.Builder{}
	b.Grow(2 + (36 + 2) + (l-1)*(1+36+2))

	b.WriteString(`{"`)
	b.Write(s[0].StringBytes())
	for i := 1; i < l; i++ {
		b.WriteString(`","`)
		b.Write(s[i].StringBytes())
	}
	b.WriteString(`"}`)

	return b.String(), nil
}

// MarshalJSON implements encoding/json.Marshaler
func (s IDSlice) MarshalJSON() ([]byte, error) {
	if s == nil {
		return []byte("null"), nil
	}
	l := len(s)
	if l == 0 {
		return []byte("[]"), nil
	}

	b := make([]byte, 0, 2+(36+2)+(l-1)*(1+36+2))

	b = append(b, `["`...)
	b = append(b, s[0].StringBytes()...)
	for i := 1; i < l; i++ {
		b = append(b, `","`...)
		b = append(b, s[i].StringBytes()...)
	}
	b = append(b, `"]`...)

	return b, nil
}

// UnmarshalJSON implements encoding/json.Unmarshaler
func (s *IDSlice) UnmarshalJSON(data []byte) error {
	if data == nil || string(data) == "null" {
		*s = nil
		return nil
	}
	if len(data) < 2 || data[0] != '[' || data[len(data)-1] != ']' {
		return fmt.Errorf("can't parse as uu.IDSlice because not a JSON array: %s", data)
	}

	ids := make(IDSlice, 0)

	// An array of only whitespace like "[ ]" is empty
	if len(strutil.TrimSpaceBytes(data[1:len(data)-1])) > 0 {
		for i, next := 1, 1; i < len(data); i++ {
			if data[i] == ',' || i == len(data)-1 {
				str := strutil.TrimSpaceBytes(data[next:i])
				if len(str) < 2 || str[0] != '"' || str[len(str)-1] != '"' {
					return fmt.Errorf("can't parse as uu.IDSlice because not a JSON string array: %s", data)
				}
				var id ID
				err := id.UnmarshalText(str[1 : len(str)-1])
				if err != nil {
					return fmt.Errorf("error parsing uu.IDSlice from JSON: %w", err)
				}

				ids = append(ids, id)
				next = i + 1
			}
		}
	}

	*s = ids
	return nil
}
