package uu

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/domonda/go-types/internal/collections"
	"github.com/domonda/go-types/internal/collections/settest"
	"github.com/domonda/go-types/internal/xmlattrtest"
)

// IDSet must implement the abstract set interface of the Go 1.28
// collections proposal, https://go.dev/issue/80590.
var _ collections.Set[ID, IDSet] = IDSet(nil)

var (
	testIDA = IDMustFromString("9256978d-18e6-4435-ad16-d7046d41b71a")
	testIDB = IDMustFromString("a92bb308-f0f9-43d2-b31d-c0962198c31c")
	testIDC = IDMustFromString("59a268e5-d820-4884-b120-10d1a9b0dd00")
)

func TestIDSet_AbstractSetConformance(t *testing.T) {
	settest.Run(t, MakeIDSet, IDSet(nil), testIDA, testIDB, testIDC)
}

func TestIDSet_Difference(t *testing.T) {
	// Difference is asymmetric as of the Go 1.28 collections proposal.
	// It replaces the former Diff method, which returned the symmetric
	// difference and is now SymmetricDifference. This test exists to pin
	// the new meaning down against a regression to the old one.
	x := MakeIDSet(testIDA, testIDB)
	y := MakeIDSet(testIDB, testIDC)

	if got, want := x.Difference(y), MakeIDSet(testIDA); !got.Equal(want) {
		t.Errorf("Difference() = %s, want %s", got, want)
	}
	if got, want := y.Difference(x), MakeIDSet(testIDC); !got.Equal(want) {
		t.Errorf("reversed Difference() = %s, want %s", got, want)
	}
	if got, want := x.SymmetricDifference(y), MakeIDSet(testIDA, testIDC); !got.Equal(want) {
		t.Errorf("SymmetricDifference() = %s, want %s", got, want)
	}
}

func TestIDSet_NilInsertPanics(t *testing.T) {
	// Documented behaviour: a nil IDSet is valid for every read and for
	// removals, but storing into one panics like a nil map assignment.
	defer func() {
		if recover() == nil {
			t.Error("Insert on a nil IDSet did not panic")
		}
	}()
	IDSet(nil).Insert(testIDA)
}

func TestIDSet_AllMatchesAsSlice(t *testing.T) {
	// All is the iterator form of the pre-existing AsSlice accessor.
	// They must agree, otherwise iterating a set would silently skip IDs.
	set := MakeIDSet(testIDA, testIDB, testIDC)
	fromAll := IDSlice(slices.Collect(set.All()))
	fromAll.Sort()
	fromSlice := set.Sorted()
	if !slices.Equal(fromAll, fromSlice) {
		t.Errorf("All() = %v, Sorted() = %v", fromAll, fromSlice)
	}
}

func TestMakeIDSetFromStrings(t *testing.T) {
	got, err := MakeIDSetFromStrings([]string{testIDA.String(), testIDB.String(), testIDA.String()})
	if err != nil {
		t.Fatalf("MakeIDSetFromStrings returned %v", err)
	}
	if want := MakeIDSet(testIDA, testIDB); !got.Equal(want) {
		t.Errorf("MakeIDSetFromStrings() = %s, want %s", got, want)
	}

	// A single invalid string must fail the whole call instead of
	// silently producing a set that is missing IDs.
	got, err = MakeIDSetFromStrings([]string{testIDA.String(), "not-an-uuid"})
	if err == nil {
		t.Errorf("MakeIDSetFromStrings() of an invalid string = %s, want an error", got)
	}
	if got != nil {
		t.Errorf("MakeIDSetFromStrings() of an invalid string = %s, want nil", got)
	}

	type customString string
	got, err = MakeIDSetFromStrings([]customString{customString(testIDA.String()), customString(testIDB.String())})
	if err != nil {
		t.Fatalf("MakeIDSetFromStrings(customString) returned %v", err)
	}
	if want := MakeIDSet(testIDA, testIDB); !got.Equal(want) {
		t.Errorf("MakeIDSetFromStrings(customString) = %s, want %s", got, want)
	}
	if got := MakeIDSetMustFromStrings(customString(testIDA.String()), customString(testIDB.String())); !got.Equal(MakeIDSet(testIDA, testIDB)) {
		t.Errorf("MakeIDSetMustFromStrings(customString) = %s, want %s", got, MakeIDSet(testIDA, testIDB))
	}
	got, err = MakeIDSetFromStrings([]customString{customString(testIDA.String()), "not-an-uuid"})
	if err == nil || got != nil {
		t.Errorf("MakeIDSetFromStrings(invalid customString) = (%v, %v), want (nil, error)", got, err)
	}
}

func TestMakeIDSetMustFromStrings(t *testing.T) {
	got := MakeIDSetMustFromStrings(testIDA.String(), testIDB.String())
	if want := MakeIDSet(testIDA, testIDB); !got.Equal(want) {
		t.Errorf("MakeIDSetMustFromStrings() = %s, want %s", got, want)
	}

	t.Run("panics on an invalid string", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Error("MakeIDSetMustFromStrings of an invalid string did not panic")
			}
		}()
		MakeIDSetMustFromStrings("not-an-uuid")
	})

	t.Run("panics on an invalid customString", func(t *testing.T) {
		type customString string
		defer func() {
			if recover() == nil {
				t.Error("MakeIDSetMustFromStrings of an invalid customString did not panic")
			}
		}()
		MakeIDSetMustFromStrings(customString("not-an-uuid"))
	})
}

func TestIDSetFromString(t *testing.T) {
	// IDSetFromString has to parse back what IDSet.String() writes,
	// which is the "set" prefix followed by the slice format, but it
	// also accepts the bare formats used in logs and SQL dumps.
	tests := []struct {
		str  string
		want IDSet
	}{
		{str: MakeIDSet(testIDA, testIDB).String(), want: MakeIDSet(testIDA, testIDB)},
		{str: "[" + testIDA.String() + "," + testIDB.String() + "]", want: MakeIDSet(testIDA, testIDB)},
		{str: testIDA.String() + ", " + testIDB.String(), want: MakeIDSet(testIDA, testIDB)},
		{str: "null", want: nil},
		{str: "NULL", want: nil},
		{str: "", want: nil},
		{str: "[]", want: nil},
		{str: "set[]", want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.str, func(t *testing.T) {
			got, err := IDSetFromString(tt.str)
			if err != nil {
				t.Fatalf("IDSetFromString(%q) returned %v", tt.str, err)
			}
			if !got.Equal(tt.want) {
				t.Errorf("IDSetFromString(%q) = %s, want %s", tt.str, got, tt.want)
			}
			if tt.want == nil && got != nil {
				t.Errorf("IDSetFromString(%q) = %s, want nil", tt.str, got)
			}
		})
	}

	if got, err := IDSetFromString("[not-an-uuid]"); err == nil {
		t.Errorf("IDSetFromString of an invalid ID = %s, want an error", got)
	}

	type customString string
	got, err := IDSetFromString(customString(MakeIDSet(testIDA, testIDB).String()))
	if err != nil {
		t.Fatalf("IDSetFromString(customString) returned %v", err)
	}
	if want := MakeIDSet(testIDA, testIDB); !got.Equal(want) {
		t.Errorf("IDSetFromString(customString) = %s, want %s", got, want)
	}
}

func TestIDSetMust(t *testing.T) {
	// Without values the result is nil, not an allocated empty set,
	// so that it is written as SQL NULL and JSON null.
	if got := IDSetMust[string](); got != nil {
		t.Errorf("IDSetMust() = %s, want nil", got)
	}
	got := IDSetMust(testIDA.String(), testIDB.String())
	if want := MakeIDSet(testIDA, testIDB); !got.Equal(want) {
		t.Errorf("IDSetMust() = %s, want %s", got, want)
	}
	if got := IDSetMust(testIDA, testIDB); !got.Equal(MakeIDSet(testIDA, testIDB)) {
		t.Errorf("IDSetMust() of IDs = %s, want %s", got, MakeIDSet(testIDA, testIDB))
	}

	t.Run("panics on an invalid ID", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Error("IDSetMust of an invalid ID did not panic")
			}
		}()
		IDSetMust("not-an-uuid")
	})
}

func TestIDSet_Strings(t *testing.T) {
	// Sorted, because the map iteration order of a set is undefined
	// and callers compare or log the result.
	got := MakeIDSet(testIDA, testIDB, testIDC).Strings()
	want := []string{testIDA.String(), testIDB.String(), testIDC.String()}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("Strings() = %v, want %v", got, want)
	}
	if got := IDSet(nil).Strings(); got != nil {
		t.Errorf("Strings() of a nil set = %v, want nil", got)
	}
}

func TestIDSet_StringAndPrettyString(t *testing.T) {
	// Built from the sorted ID strings rather than from Sorted(), so
	// the assertion does not restate the implementation: String is literally
	// "set" + Sorted().String(), and comparing against that would pass
	// even if both regressed together.
	ids := []string{testIDA.String(), testIDB.String()}
	slices.Sort(ids)
	want := "set[" + strings.Join(ids, ",") + "]"

	set := MakeIDSet(testIDA, testIDB)
	if got := set.String(); got != want {
		t.Errorf("String() = %s, want %s", got, want)
	}
	// PrettyString deliberately drops the "set" prefix that String carries:
	// it is s.Sorted().PrettyString(), so an IDSet and an IDSlice with
	// the same IDs pretty-print identically. Only String round-trips through
	// IDSetFromString, which strips that prefix.
	if got, want := set.PrettyString(), "["+strings.Join(ids, ",")+"]"; got != want {
		t.Errorf("PrettyString() = %s, want %s", got, want)
	}
	if got, want := IDSet(nil).String(), "set[]"; got != want {
		t.Errorf("String() of a nil set = %s, want %s", got, want)
	}
}

// TestIDSet_StringMatchesStringsOrder checks that String, which sorts
// with ID.Less, lists the IDs in the same order as Strings, which sorts
// the ID strings, so the two representations of a set never disagree.
// The IDs differ in their first and last bytes so that only the
// canonical byte order puts them in string order.
func TestIDSet_StringMatchesStringsOrder(t *testing.T) {
	set := MakeIDSet(
		IDMustFromString("00000000-0000-4000-8000-0000000000ff"),
		IDMustFromString("ff000000-0000-4000-8000-000000000000"),
		IDMustFromString("0000ff00-0000-4000-8000-000000000001"),
		testIDA,
		testIDB,
		testIDC,
	)
	if got, want := set.String(), "set["+strings.Join(set.Strings(), ",")+"]"; got != want {
		t.Errorf("String() = %s, want order of Strings() %s", got, want)
	}
}

func TestIDSet_GetOne(t *testing.T) {
	if got := MakeIDSet(testIDA).GetOne(); got != testIDA {
		t.Errorf("GetOne() of a one element set = %s, want %s", got, testIDA)
	}
	// IDNil is the documented result for an empty set, so callers can use
	// it without a separate emptiness check.
	if got := IDSet(nil).GetOne(); got != IDNil {
		t.Errorf("GetOne() of a nil set = %s, want %s", got, IDNil)
	}
}

func TestIDSet_AsSet(t *testing.T) {
	// AsSet exists only to implement the IDs interface, so it must return the
	// receiver itself rather than a copy. Assert aliasing, not equality:
	// maps.Equal would also hold for maps.Clone(s), and callers of the IDs
	// interface may store through the returned map.
	set := MakeIDSet(testIDA)
	got := set.AsSet()
	if !maps.Equal(got, set) {
		t.Errorf("AsSet() = %s, want %s", got, set)
	}
	got.Insert(testIDB)
	if !set.Contains(testIDB) {
		t.Error("AsSet() returned a copy, want a view of the receiver")
	}
}

func TestIDSet_ForEach(t *testing.T) {
	set := MakeIDSet(testIDA, testIDB, testIDC)
	var visited IDSlice
	err := set.ForEach(func(id ID) error {
		visited = append(visited, id)
		return nil
	})
	if err != nil {
		t.Fatalf("ForEach returned %v", err)
	}
	visited.Sort()
	if want := set.Sorted(); !visited.Equal(want) {
		t.Errorf("ForEach visited %s, want %s", visited, want)
	}

	// A callback error stops the loop immediately, which is what makes
	// a sentinel error usable as a break.
	stop := errors.New("stop")
	count := 0
	err = set.ForEach(func(ID) error {
		count++
		return stop
	})
	if !errors.Is(err, stop) {
		t.Errorf("ForEach returned %v, want %v", err, stop)
	}
	if count != 1 {
		t.Errorf("ForEach called the callback %d times after an error, want 1", count)
	}
}

func TestIDSet_IsEmptyAndIsNull(t *testing.T) {
	// IsEmpty and IsNull differ only for the allocated empty set:
	// a nil set is both, an allocated empty set is only empty.
	// Value and MarshalJSON use nil to write SQL NULL and JSON null.
	tests := []struct {
		name       string
		set        IDSet
		wantEmpty  bool
		wantIsNull bool
	}{
		{name: "nil", set: nil, wantEmpty: true, wantIsNull: true},
		{name: "allocated empty", set: make(IDSet), wantEmpty: true, wantIsNull: false},
		{name: "non empty", set: MakeIDSet(testIDA), wantEmpty: false, wantIsNull: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.set.IsEmpty(); got != tt.wantEmpty {
				t.Errorf("IsEmpty() = %t, want %t", got, tt.wantEmpty)
			}
			if got := tt.set.IsNull(); got != tt.wantIsNull {
				t.Errorf("IsNull() = %t, want %t", got, tt.wantIsNull)
			}
		})
	}
}

func TestIDSet_MarshalAndUnmarshalText(t *testing.T) {
	set := MakeIDSet(testIDA, testIDB)
	text, err := set.MarshalText()
	if err != nil {
		t.Fatalf("MarshalText returned %v", err)
	}
	// Compared against the literal, not against set.String(), which is what
	// MarshalText returns verbatim.
	ids := []string{testIDA.String(), testIDB.String()}
	slices.Sort(ids)
	if want := "set[" + strings.Join(ids, ",") + "]"; string(text) != want {
		t.Errorf("MarshalText() = %s, want %s", text, want)
	}

	var parsed IDSet
	if err := parsed.UnmarshalText(text); err != nil {
		t.Fatalf("UnmarshalText returned %v", err)
	}
	if !parsed.Equal(set) {
		t.Errorf("UnmarshalText() = %s, want %s", parsed, set)
	}

	if err := parsed.UnmarshalText([]byte("[not-an-uuid]")); err == nil {
		t.Error("UnmarshalText of an invalid ID returned no error")
	}
	// A 16 character element must not be taken as raw binary UUID bytes
	if err := parsed.UnmarshalText([]byte("[abcdefghijklmnop]")); err == nil {
		t.Error("UnmarshalText of a 16 character element returned no error")
	}
}

func TestIDSet_ScanAndValue(t *testing.T) {
	set := MakeIDSet(testIDA, testIDB)

	value, err := set.Value()
	if err != nil {
		t.Fatalf("Value returned %v", err)
	}
	// Value writes the sorted slice, so that the SQL literal of a set
	// is deterministic.
	wantValue, err := set.Sorted().Value()
	if err != nil {
		t.Fatalf("IDSlice.Value returned %v", err)
	}
	if value != wantValue {
		t.Errorf("Value() = %v, want %v", value, wantValue)
	}

	// Scan assigns a new map, so it works on an uninitialized variable.
	var scanned IDSet
	if err := scanned.Scan(value); err != nil {
		t.Fatalf("Scan returned %v", err)
	}
	if !scanned.Equal(set) {
		t.Errorf("Scan() = %s, want %s", scanned, set)
	}

	// The nil map is SQL NULL in both directions.
	if value, err := IDSet(nil).Value(); err != nil || value != nil {
		t.Errorf("Value() of a nil set = %v, %v, want nil, nil", value, err)
	}
	if err := scanned.Scan(nil); err != nil {
		t.Fatalf("Scan(nil) returned %v", err)
	}
	if scanned != nil {
		t.Errorf("Scan(nil) = %s, want nil", scanned)
	}

	if err := scanned.Scan(123); err == nil {
		t.Error("Scan of an unsupported type returned no error")
	}
}

func TestIDSet_MarshalAndUnmarshalJSON(t *testing.T) {
	set := MakeIDSet(testIDA, testIDB)

	data, err := json.Marshal(set)
	if err != nil {
		t.Fatalf("Marshal returned %v", err)
	}
	// Sorted, so that the JSON of a set is deterministic and comparable.
	wantData, err := set.Sorted().MarshalJSON()
	if err != nil {
		t.Fatalf("IDSlice.MarshalJSON returned %v", err)
	}
	if string(data) != string(wantData) {
		t.Errorf("Marshal() = %s, want %s", data, wantData)
	}

	var parsed IDSet
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("Unmarshal returned %v", err)
	}
	if !parsed.Equal(set) {
		t.Errorf("Unmarshal() = %s, want %s", parsed, set)
	}

	// The nil map is JSON null in both directions.
	data, err = json.Marshal(IDSet(nil))
	if err != nil {
		t.Fatalf("Marshal of a nil set returned %v", err)
	}
	if string(data) != "null" {
		t.Errorf("Marshal of a nil set = %s, want null", data)
	}
	// JSON null is the nil set and the empty array the allocated empty one,
	// mirroring MarshalJSON exactly. A nil result panics when inserted into,
	// like the nil map a SQL NULL scans to, so callers must nil-check first.
	// IDSlice.UnmarshalJSON uses the same null <-> nil rule.
	for _, tt := range []struct {
		json    string
		wantNil bool
	}{
		{json: "null", wantNil: true},
		{json: "[]", wantNil: false},
	} {
		// Both a nil and an already allocated receiver must land in the same
		// state, so the result never depends on what the variable held before.
		for _, receiver := range []IDSet{nil, MakeIDSet(testIDA, testIDB)} {
			if err := json.Unmarshal([]byte(tt.json), &receiver); err != nil {
				t.Fatalf("Unmarshal of %s returned %v", tt.json, err)
			}
			if (receiver == nil) != tt.wantNil {
				t.Errorf("Unmarshal of %s: nil = %t, want %t", tt.json, receiver == nil, tt.wantNil)
			}
			if receiver.Len() != 0 {
				t.Errorf("Unmarshal of %s = %s, want empty", tt.json, receiver)
			}
			// Round trip: it must marshal back to what it came from.
			if got, err := json.Marshal(receiver); err != nil || string(got) != tt.json {
				t.Errorf("Marshal(Unmarshal(%s)) = %s, %v, want %s", tt.json, got, err, tt.json)
			}
		}
	}

	if err := parsed.UnmarshalJSON([]byte(`["not-an-uuid"]`)); err == nil {
		t.Error("Unmarshal of an invalid ID returned no error")
	}
	// A JSON string is text, a 16 character string
	// must not be taken as raw binary UUID bytes
	if err := parsed.UnmarshalJSON([]byte(`["abcdefghijklmnop"]`)); err == nil {
		t.Error("Unmarshal of a 16 character string returned no error")
	}
}

// TestIDSet_NullVsEmpty pins null and empty apart in both directions. Before,
// Value and MarshalJSON went through Sorted, which is a nil IDSlice for
// an empty set and therefore wrote SQL NULL / JSON null: an allocated empty set
// was indistinguishable from a nil one, so storing an empty set wrote NULL to
// the column.
func TestIDSet_NullVsEmpty(t *testing.T) {
	t.Run("SQL round trips all three states", func(t *testing.T) {
		cases := []struct {
			name  string
			set   IDSet
			value driver.Value
		}{
			{name: "nil is NULL", set: nil, value: nil},
			{name: "empty is the empty array", set: make(IDSet), value: `{}`},
			{name: "populated is an array", set: MakeIDSet(testIDA), value: `{"` + testIDA.String() + `"}`},
		}
		for _, tt := range cases {
			t.Run(tt.name, func(t *testing.T) {
				got, err := tt.set.Value()
				if err != nil {
					t.Fatalf("Value returned %v", err)
				}
				if got != tt.value {
					t.Errorf("Value() = %#v, want %#v", got, tt.value)
				}
				// Scan must read it back to the state it came from,
				// including nil for NULL: that is what makes NULL and
				// the empty array distinguishable in a round trip.
				var back IDSet
				if err := back.Scan(got); err != nil {
					t.Fatalf("Scan(%#v) returned %v", got, err)
				}
				if (back == nil) != (tt.set == nil) {
					t.Errorf("Scan(Value()) nilness = %t, want %t", back == nil, tt.set == nil)
				}
				if !back.Equal(tt.set) {
					t.Errorf("Scan(Value()) = %s, want %s", back, tt.set)
				}
			})
		}
	})

	t.Run("JSON distinguishes them too", func(t *testing.T) {
		for _, tt := range []struct {
			set  IDSet
			want string
		}{
			{set: nil, want: "null"},
			{set: make(IDSet), want: "[]"},
		} {
			got, err := json.Marshal(tt.set)
			if err != nil {
				t.Fatalf("Marshal returned %v", err)
			}
			if string(got) != tt.want {
				t.Errorf("Marshal(%v) = %s, want %s", tt.set, got, tt.want)
			}
		}
		// Both round trip, because UnmarshalJSON mirrors MarshalJSON.
		for _, tt := range []struct {
			json    string
			wantNil bool
		}{
			{json: "null", wantNil: true},
			{json: "[]", wantNil: false},
		} {
			var s IDSet
			if err := json.Unmarshal([]byte(tt.json), &s); err != nil {
				t.Fatalf("Unmarshal of %s returned %v", tt.json, err)
			}
			if (s == nil) != tt.wantNil {
				t.Errorf("Unmarshal of %s: nil = %t, want %t", tt.json, s == nil, tt.wantNil)
			}
			if s.Len() != 0 {
				t.Errorf("Unmarshal of %s = %s, want empty", tt.json, s)
			}
		}
	})
}

func TestIDSet_ContainsAny(t *testing.T) {
	set := MakeIDSet(testIDA, testIDB)
	if !set.ContainsAny(testIDC, testIDB) {
		t.Error("ContainsAny of an overlapping list = false, want true")
	}
	if set.ContainsAny(testIDC) {
		t.Error("ContainsAny of a disjoint list = true, want false")
	}
	if set.ContainsAny() {
		t.Error("ContainsAny() without IDs = true, want false")
	}
	if IDSet(nil).ContainsAny(testIDA) {
		t.Error("ContainsAny on a nil set = true, want false")
	}
}

func TestIDSet_Sorted(t *testing.T) {
	set := MakeIDSet(testIDB, testIDA, testIDC)
	got := set.Sorted()
	want := IDSlice{testIDA, testIDB, testIDC}
	want.Sort()
	if !got.Equal(want) {
		t.Errorf("Sorted() = %s, want %s", got, want)
	}
	if got := IDSet(nil).Sorted(); got != nil {
		t.Errorf("Sorted() of a nil set = %s, want nil", got)
	}
}

// TestIDSet_MarshalXMLAttr protects against a panic: encoding/xml calls the value
// receiver MarshalText through a nil *IDSet attribute field. MarshalXMLAttr
// leaves the attribute out instead and writes a non-nil one like MarshalText.
func TestIDSet_MarshalXMLAttr(t *testing.T) {
	xmlattrtest.NilPointer(t, IDSet(nil), MakeIDSet(IDMustFromString("6ba7b810-9dad-11d1-80b4-00c04fd430c8")))
}
