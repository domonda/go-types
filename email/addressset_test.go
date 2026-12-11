package email

import (
	"database/sql/driver"
	"encoding/json"
	"encoding/xml"
	"reflect"
	"slices"
	"testing"

	"github.com/domonda/go-types/internal/collections"
	"github.com/domonda/go-types/internal/collections/settest"
	"github.com/domonda/go-types/internal/xmlattrtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAddressSet_Scan(t *testing.T) {
	tests := []struct {
		name    string
		set     AddressSet
		value   any
		want    AddressSet
		wantErr bool
	}{
		{
			name:  "SplitArray bug",
			value: "{some@example.com,if.need.of.a.''declaration.of.compliance''.please.contact.us@example.com}",
			want:  MakeAddressSet("some@example.com", "if.need.of.a.''declaration.of.compliance''.please.contact.us@example.com"),
		},
		{
			name:  "{single_quote'@example.com}",
			value: "{single_quote'@example.com}",
			want:  MakeAddressSet("single_quote'@example.com"),
		},
		// Padding around the whole literal is trimmed like around a plain
		// string, so the array must still be decoded instead of becoming
		// a single bogus element with braces and quotes
		{
			name:  "padded array literal",
			value: " {\"a@example.com\",b@example.com} ",
			want:  MakeAddressSet("a@example.com", "b@example.com"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.set.Scan(tt.value); (err != nil) != tt.wantErr {
				t.Errorf("AddressSet.Scan() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !reflect.DeepEqual(tt.set, tt.want) {
				t.Errorf("AddressSet.Scan() = %v, want %v", tt.set, tt.want)
			}
		})
	}
}

// AddressSet must implement the abstract set interface of the Go 1.28
// collections proposal, https://go.dev/issue/80590.
var _ collections.Set[Address, AddressSet] = AddressSet(nil)

func TestAddressSet_AbstractSetConformance(t *testing.T) {
	settest.Run(t, MakeAddressSet, AddressSet(nil), "a@example.com", "b@example.com", "c@example.com")
}

func TestAddressSet_Difference(t *testing.T) {
	// Difference is asymmetric as specified by the Go 1.28 collections proposal.
	x := MakeAddressSet("a@example.com", "b@example.com")
	y := MakeAddressSet("b@example.com", "c@example.com")

	if got, want := x.Difference(y), MakeAddressSet("a@example.com"); !got.Equal(want) {
		t.Errorf("Difference() = %s, want %s", got, want)
	}
	if got, want := y.Difference(x), MakeAddressSet("c@example.com"); !got.Equal(want) {
		t.Errorf("reversed Difference() = %s, want %s", got, want)
	}
	if got, want := x.SymmetricDifference(y), MakeAddressSet("a@example.com", "c@example.com"); !got.Equal(want) {
		t.Errorf("SymmetricDifference() = %s, want %s", got, want)
	}
}

// TestAddressSet_NilReceivers covers the receiver split that is specific to
// AddressSet: Add and AddSet keep pointer receivers so that they can allocate
// into a nil variable or struct field, while the value-receiver Insert and
// UnionWith of the abstract set interface panic on a nil set like a nil map
// assignment. Existing code stores into nil AddressSet struct fields through
// Add, so that behaviour must not change.
func TestAddressSet_NilReceivers(t *testing.T) {
	t.Run("Add allocates", func(t *testing.T) {
		var set AddressSet
		set.Add("a@example.com")
		if !set.Contains("a@example.com") {
			t.Error("Add on a nil AddressSet did not allocate")
		}
	})

	t.Run("Add on nil struct field allocates", func(t *testing.T) {
		// The pattern that pointer receivers exist for.
		var data struct{ Addrs AddressSet }
		data.Addrs.Add("a@example.com")
		if data.Addrs.Len() != 1 {
			t.Error("Add on a nil AddressSet struct field did not allocate")
		}
	})

	t.Run("AddSet allocates", func(t *testing.T) {
		var set AddressSet
		set.AddSet(MakeAddressSet("a@example.com"))
		if !set.Contains("a@example.com") {
			t.Error("AddSet on a nil AddressSet did not allocate")
		}
	})

	t.Run("AddSet of empty set stays nil", func(t *testing.T) {
		var set AddressSet
		set.AddSet(nil)
		if set != nil {
			t.Error("AddSet of an empty set allocated a map, want nil")
		}
	})

	t.Run("AddNormalized allocates", func(t *testing.T) {
		var set AddressSet
		if err := set.AddNormalized("Some Name <A@Example.COM>"); err != nil {
			t.Fatalf("AddNormalized returned %v", err)
		}
		if set.Len() != 1 {
			t.Error("AddNormalized on a nil AddressSet did not allocate")
		}
	})

	t.Run("AddAddressPart allocates", func(t *testing.T) {
		var set AddressSet
		if err := set.AddAddressPart("Some Name <a@example.com>"); err != nil {
			t.Fatalf("AddAddressPart returned %v", err)
		}
		if !set.Contains("a@example.com") {
			t.Errorf("AddAddressPart on a nil AddressSet = %v, want a@example.com", set.Sorted())
		}
	})

	t.Run("Insert panics", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Error("Insert on a nil AddressSet did not panic")
			}
		}()
		AddressSet(nil).Insert("a@example.com")
	})

	t.Run("UnionWith panics", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Error("UnionWith on a nil AddressSet did not panic")
			}
		}()
		AddressSet(nil).UnionWith(MakeAddressSet("a@example.com"))
	})
}

func TestNormalizedAddressSet(t *testing.T) {
	// Normalizing on construction is what makes the set deduplicate
	// addresses that only differ in case or display name spelling.
	got, err := NormalizedAddressSet("A@Example.COM", "a@example.com")
	if err != nil {
		t.Fatalf("NormalizedAddressSet returned %v", err)
	}
	if want := MakeAddressSet("a@example.com"); !got.Equal(want) {
		t.Errorf("NormalizedAddressSet() = %s, want %s", got, want)
	}

	got, err = NormalizedAddressSet("a@example.com", "Hello World!")
	if err == nil {
		t.Errorf("NormalizedAddressSet() of an invalid address = %s, want an error", got)
	}
	if got != nil {
		t.Errorf("NormalizedAddressSet() of an invalid address = %s, want nil", got)
	}

	type customString string
	got, err = NormalizedAddressSet(customString("A@Example.COM"), customString("a@example.com"))
	if err != nil || !got.Equal(MakeAddressSet("a@example.com")) {
		t.Errorf("NormalizedAddressSet(customString) = (%s, %v), want ({a@example.com}, nil)", got, err)
	}
}

func TestNormalizedAddressPartSet(t *testing.T) {
	// Unlike NormalizedAddressSet this drops the display name, so two
	// addresses of the same mailbox with different names collapse into one.
	got, err := NormalizedAddressPartSet("Some Name <A@Example.COM>", "Other Name <a@example.com>")
	if err != nil {
		t.Fatalf("NormalizedAddressPartSet returned %v", err)
	}
	if want := MakeAddressSet("a@example.com"); !got.Equal(want) {
		t.Errorf("NormalizedAddressPartSet() = %s, want %s", got, want)
	}

	got, err = NormalizedAddressPartSet("Hello World!")
	if err == nil {
		t.Errorf("NormalizedAddressPartSet() of an invalid address = %s, want an error", got)
	}
	if got != nil {
		t.Errorf("NormalizedAddressPartSet() of an invalid address = %s, want nil", got)
	}

	type customString string
	got, err = NormalizedAddressPartSet(customString("Some Name <A@Example.COM>"), customString("a@example.com"))
	if err != nil || !got.Equal(MakeAddressSet("a@example.com")) {
		t.Errorf("NormalizedAddressPartSet(customString) = (%s, %v), want ({a@example.com}, nil)", got, err)
	}
}

func TestAddressSet_AddNormalizedAndAddAddressPart_Errors(t *testing.T) {
	// An invalid address must not end up in the set unnormalized.
	var set AddressSet
	if err := set.AddNormalized("Hello World!"); err == nil {
		t.Error("AddNormalized of an invalid address returned no error")
	}
	if err := set.AddAddressPart("Hello World!"); err == nil {
		t.Error("AddAddressPart of an invalid address returned no error")
	}
	if !set.IsEmpty() {
		t.Errorf("set = %s after failed inserts, want empty", set)
	}
}

func TestAddressSet_IsEmptyAndIsNull(t *testing.T) {
	// IsEmpty and IsNull differ only for the allocated empty set:
	// a nil set is both, an allocated empty set is only empty.
	// Value uses nil to write SQL NULL.
	tests := []struct {
		name       string
		set        AddressSet
		wantEmpty  bool
		wantIsNull bool
	}{
		{name: "nil", set: nil, wantEmpty: true, wantIsNull: true},
		{name: "allocated empty", set: MakeAddressSet(), wantEmpty: true, wantIsNull: false},
		{name: "non empty", set: MakeAddressSet("a@example.com"), wantEmpty: false, wantIsNull: false},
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

func TestAddressSet_GetOne(t *testing.T) {
	if got := MakeAddressSet("a@example.com").GetOne(); got != "a@example.com" {
		t.Errorf("GetOne() of a one element set = %s, want a@example.com", got)
	}
	// The empty Address is the documented result for an empty set,
	// so callers can use it without a separate emptiness check.
	if got := AddressSet(nil).GetOne(); got != "" {
		t.Errorf("GetOne() of a nil set = %s, want the empty address", got)
	}
}

func TestAddressSet_Strings(t *testing.T) {
	// The one element case skips the sort, so all three sizes need checking.
	if got := AddressSet(nil).Strings(); got != nil {
		t.Errorf("Strings() of a nil set = %v, want nil", got)
	}
	if got, want := MakeAddressSet("a@example.com").Strings(), []string{"a@example.com"}; !slices.Equal(got, want) {
		t.Errorf("Strings() of a one element set = %v, want %v", got, want)
	}
	got := MakeAddressSet("c@example.com", "a@example.com", "b@example.com").Strings()
	want := []string{"a@example.com", "b@example.com", "c@example.com"}
	if !slices.Equal(got, want) {
		t.Errorf("Strings() = %v, want %v", got, want)
	}
}

func TestAddressSet_Normalized(t *testing.T) {
	got, err := MakeAddressSet("A@Example.COM", "Some Name <B@example.com>").Normalized()
	if err != nil {
		t.Fatalf("Normalized returned %v", err)
	}
	if want := MakeAddressSet("a@example.com", `"Some Name" <b@example.com>`); !got.Equal(want) {
		t.Errorf("Normalized() = %s, want %s", got, want)
	}

	// An empty set is returned unchanged without allocating a new map.
	empty := AddressSet(nil)
	if got, err := empty.Normalized(); err != nil || got != nil {
		t.Errorf("Normalized() of a nil set = %s, %v, want nil, nil", got, err)
	}

	// On error the original set is returned, so a caller that ignores
	// the error keeps working with the unnormalized addresses.
	set := MakeAddressSet("Hello World!")
	if got, err := set.Normalized(); err == nil || !got.Equal(set) {
		t.Errorf("Normalized() of an invalid address = %s, %v, want the original set and an error", got, err)
	}
}

func TestAddressSet_ValidateAndValid(t *testing.T) {
	valid := MakeAddressSet("a@example.com", "b@example.com")
	if err := valid.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil", err)
	}
	if !valid.Valid() {
		t.Error("Valid() = false, want true")
	}

	invalid := MakeAddressSet("Hello World!")
	if err := invalid.Validate(); err == nil {
		t.Error("Validate() of an invalid address = nil, want an error")
	}
	if invalid.Valid() {
		t.Error("Valid() of an invalid address = true, want false")
	}

	if err := AddressSet(nil).Validate(); err != nil {
		t.Errorf("Validate() of a nil set = %v, want nil", err)
	}
}

func TestAddressSet_ValidAndNormalized(t *testing.T) {
	tests := []struct {
		name string
		set  AddressSet
		want bool
	}{
		{name: "normalized", set: MakeAddressSet("a@example.com", "b@example.com"), want: true},
		{name: "nil", set: nil, want: true},
		{name: "invalid", set: MakeAddressSet("Hello World!"), want: false},
		// Normalizing lowercases the address part, so the set changes.
		{name: "not normalized", set: MakeAddressSet("A@Example.COM"), want: false},
		// Two addresses that normalize to the same one collapse, which
		// changes the length instead of the elements.
		{name: "collapsing to fewer elements", set: MakeAddressSet("A@example.com", "a@example.com"), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.set.ValidAndNormalized(); got != tt.want {
				t.Errorf("ValidAndNormalized() = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestAddressSet_ScanNonArray(t *testing.T) {
	tests := []struct {
		name    string
		value   any
		want    AddressSet
		wantErr bool
	}{
		// A plain string is an address list, not an array literal,
		// so that a non-array SQL column can be scanned too.
		{name: "plain string", value: "a@example.com", want: MakeAddressSet("a@example.com")},
		{name: "plain address list", value: `"Doe, John" <john@example.com>, b@example.com`, want: MakeAddressSet(`"Doe, John" <john@example.com>`, "b@example.com")},
		// One address with an unquoted comma in its display name, which
		// ParseAddress accepts, must stay one valid element that Value can
		// write, not become the invalid element "Doe" and another one.
		{name: "unquoted comma in display name", value: `Doe, John <john@example.com>`, want: MakeAddressSet(`Doe, John <john@example.com>`)},
		// The addresses are not normalized, so that two spellings of the
		// same address stay two elements like they were written
		{name: "plain list not normalized", value: "A@Example.com, a@example.com", want: MakeAddressSet("A@Example.com", "a@example.com")},
		// json and jsonb columns
		{name: "JSON array", value: `["a@example.com", "A@Example.com"]`, want: MakeAddressSet("a@example.com", "A@Example.com")},
		{name: "JSON object", value: `{"a@example.com": {}, "b@example.com": {}}`, want: MakeAddressSet("a@example.com", "b@example.com")},
		{name: "JSON string", value: `"a@example.com, b@example.com"`, want: MakeAddressSet("a@example.com", "b@example.com")},
		{name: "empty JSON array", value: `[]`, want: AddressSet{}},
		{name: "JSON array of numbers", value: `[1, 2]`, wantErr: true},
		// Like the padded array elements below, the padding of a plain
		// string is not part of the address, else " a@example.com " and
		// "a@example.com" would be different members of the set.
		{name: "padded plain string", value: " a@example.com\t", want: MakeAddressSet("a@example.com")},
		{name: "padded plain bytes", value: []byte(" a@example.com "), want: MakeAddressSet("a@example.com")},
		// Whitespace only and the empty string are no addresses
		{name: "whitespace only plain string", value: "  ", want: nil},
		{name: "bytes", value: []byte(`{a@example.com,b@example.com}`), want: MakeAddressSet("a@example.com", "b@example.com")},
		{name: "empty array", value: "{}", want: AddressSet{}},
		// A hand written literal, unlike PostgreSQL output, may pad its
		// elements. The padding is not part of the address.
		{name: "padded elements", value: "{ a@example.com , b@example.com }", want: MakeAddressSet(" a@example.com ", " b@example.com ")},
		{name: "whitespace only array", value: "{ }", want: AddressSet{}},
		// Regression cases for the array codec swap (nullable.SplitArray ->
		// notnull.StringArray). Each behaves differently than before, so each
		// is pinned rather than left to be discovered in production.
		// A SQL NULL element used to become the address literally spelled NULL.
		{name: "NULL element", value: "{NULL}", wantErr: true},
		// Quoted, it is the ordinary string "NULL", not a SQL NULL.
		{name: "quoted NULL element", value: `{"NULL"}`, want: MakeAddressSet("NULL")},
		// A trailing comma used to be accepted and yield one element.
		{name: "trailing comma", value: "{a@example.com,}", wantErr: true},
		// Backslash escapes are unescaped now; before, both backslashes stayed.
		{name: "escaped backslash", value: `{"a\\b@example.com"}`, want: MakeAddressSet(`a\b@example.com`)},
		// A nested literal used to yield the inner braces as a single address.
		{name: "nested array", value: "{{a@example.com}}", wantErr: true},
		{name: "null", value: nil, want: nil},
		{name: "empty string", value: "", want: nil},
		{name: "invalid array", value: "{,}", wantErr: true},
		{name: "unsupported type", value: 123, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var set AddressSet
			err := set.Scan(tt.value)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Scan() error = %v, wantErr %t", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if !reflect.DeepEqual(set, tt.want) {
				t.Errorf("Scan() = %s, want %s", set, tt.want)
			}
		})
	}

	// The scanned address with an unquoted comma in its name writes back
	var set AddressSet
	require.NoError(t, set.Scan(`Doe, John <john@example.com>`))
	_, err := set.Value()
	assert.NoError(t, err)
}

func TestAddressSet_Value(t *testing.T) {
	// The nil map is SQL NULL, the empty set the empty array literal.
	if got, err := AddressSet(nil).Value(); err != nil || got != nil {
		t.Errorf("Value() of a nil set = %v, %v, want nil, nil", got, err)
	}
	if got, err := MakeAddressSet().Value(); err != nil || got != "{}" {
		t.Errorf("Value() of an empty set = %v, %v, want {}, nil", got, err)
	}

	// Sorted, so that the SQL literal of a set is deterministic.
	got, err := MakeAddressSet("b@example.com", "a@example.com").Value()
	if err != nil {
		t.Fatalf("Value returned %v", err)
	}
	if want := `{"a@example.com","b@example.com"}`; got != want {
		t.Errorf("Value() = %v, want %s", got, want)
	}
}

// AddressSet is a collection: Value and MarshalJSON write the addresses as
// stored, so that two spellings of the same address stay two elements and
// the set reads back with all its elements. MarshalJSON writes a sorted
// JSON array that round-trips every set, also with invalid addresses.
// Value trims the surrounding whitespace of valid addresses and refuses an
// invalid address, because the database is where it would stay.
func TestAddressSet_ValueAndMarshalJSONAsStored(t *testing.T) {
	tests := []struct {
		set      AddressSet
		wantSQL  driver.Value
		wantJSON string
	}{
		{set: nil, wantSQL: nil, wantJSON: `null`},
		{set: MakeAddressSet(), wantSQL: "{}", wantJSON: `[]`},
		{set: MakeAddressSet("B@Example.com", "b@example.com", "a@example.com"), wantSQL: `{"B@Example.com","a@example.com","b@example.com"}`, wantJSON: `["B@Example.com","a@example.com","b@example.com"]`},
		{set: MakeAddressSet(" a@example.com", "a@example.com"), wantSQL: `{" a@example.com","a@example.com"}`, wantJSON: `[" a@example.com","a@example.com"]`},
	}
	for _, tt := range tests {
		v, err := tt.set.Value()
		if err != nil || v != tt.wantSQL {
			t.Errorf("Value() of %v = %v, %v, want %v, nil", tt.set, v, err, tt.wantSQL)
		}

		j, err := json.Marshal(tt.set)
		if err != nil || string(j) != tt.wantJSON {
			t.Errorf("json.Marshal of %v = %s, %v, want %s, nil", tt.set, j, err, tt.wantJSON)
		}
		var decoded AddressSet
		if err := json.Unmarshal(j, &decoded); err != nil || !reflect.DeepEqual(decoded, tt.set) {
			t.Errorf("json.Unmarshal(%s) = %v, %v; want %v", j, decoded, err, tt.set)
		}
	}

	invalid := MakeAddressSet("B@Example.com", "invalid", "")
	if _, err := invalid.Value(); err != nil {
		t.Errorf("Value() of %v = %v, want the keys as stored", invalid, err)
	}
	j, err := json.Marshal(invalid)
	if err != nil || string(j) != `["","B@Example.com","invalid"]` {
		t.Errorf("json.Marshal of %v = %s, %v", invalid, j, err)
	}
	var decoded AddressSet
	if err := json.Unmarshal(j, &decoded); err != nil || !reflect.DeepEqual(decoded, invalid) {
		t.Errorf("JSON round trip of %v = %v, %v", invalid, decoded, err)
	}
}

// TestAddressSet_ValueScanRoundTrip pins down that Scan is the inverse of
// Value. Both use the same PostgreSQL array codec, so the quotes and the
// backslash escapes that Value writes have to be consumed again by Scan
// instead of ending up inside the addresses.
func TestAddressSet_ValueScanRoundTrip(t *testing.T) {
	sets := []AddressSet{
		MakeAddressSet(),
		MakeAddressSet("a@example.com"),
		MakeAddressSet("b@example.com", "a@example.com"),
		// A display name is quoted by Value and contains the comma and
		// the double quotes that the array format has to escape.
		MakeAddressSet(`"Doe, John" <john@example.com>`, "a@example.com"),
		MakeAddressSet("single_quote'@example.com"),
		MakeAddressSet("", "a@example.com"),
	}
	for _, want := range sets {
		t.Run(want.String(), func(t *testing.T) {
			value, err := want.Value()
			if err != nil {
				t.Fatalf("Value returned %v", err)
			}
			var got AddressSet
			if err := got.Scan(value); err != nil {
				t.Fatalf("Scan(%v) returned %v", value, err)
			}
			if !got.Equal(want) {
				t.Errorf("Scan(Value()) = %s, want %s", got, want)
			}
		})
	}
}

func TestAddressSet_ScanQuotedArrayElements(t *testing.T) {
	// The PostgreSQL array literal that Value writes quotes every element.
	// Before the quotes were kept, so the addresses came back as
	// `"a@example.com"` including the quote characters.
	var set AddressSet
	if err := set.Scan(`{"a@example.com","b@example.com"}`); err != nil {
		t.Fatalf("Scan returned %v", err)
	}
	if want := MakeAddressSet("a@example.com", "b@example.com"); !set.Equal(want) {
		t.Errorf("Scan() = %s, want %s", set, want)
	}

	// A quoted element may contain the separator and escaped quotes.
	if err := set.Scan(`{"\"Doe, John\" <john@example.com>"}`); err != nil {
		t.Fatalf("Scan returned %v", err)
	}
	if want := MakeAddressSet(`"Doe, John" <john@example.com>`); !set.Equal(want) {
		t.Errorf("Scan() of an escaped element = %s, want %s", set, want)
	}
}

func TestAddressSet_AddressListAndString(t *testing.T) {
	set := MakeAddressSet("b@example.com", "a@example.com")
	if got, want := set.AddressList(), AddressList("a@example.com, b@example.com"); got != want {
		t.Errorf("AddressList() = %s, want %s", got, want)
	}
	// The literal, not string(set.AddressList()), which is what String
	// returns verbatim; comparing the two checks the code against itself.
	if got, want := set.String(), "a@example.com, b@example.com"; got != want {
		t.Errorf("String() = %s, want %s", got, want)
	}

	// Unlike the address types, String doesn't normalize: normalizing would
	// merge the two spellings, and String has to list every element.
	set = MakeAddressSet("B@Example.com", "b@example.com")
	if got, want := set.String(), "B@Example.com, b@example.com"; got != want {
		t.Errorf("String() = %s, want %s", got, want)
	}
}

// TestAddressSet_StringNilVsEmpty pins the three renderings apart. A nil and an
// allocated empty set are both empty address lists, so before the nil case was
// added they printed identically as "" and a %s in a log line could not tell a
// missing field from an empty one. AddressList keeps returning the joined list
// for both, since "" is what the empty list is.
func TestAddressSet_StringNilVsEmpty(t *testing.T) {
	if got, want := AddressSet(nil).String(), "<nil>"; got != want {
		t.Errorf("String() of a nil set = %q, want %q", got, want)
	}
	if got, want := MakeAddressSet().String(), ""; got != want {
		t.Errorf("String() of an allocated empty set = %q, want %q", got, want)
	}
	if got, want := MakeAddressSet("a@example.com").String(), "a@example.com"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
	// AddressList is unchanged: it is the joined list for every set.
	if got := AddressSet(nil).AddressList(); got != "" {
		t.Errorf("AddressList() of a nil set = %q, want the empty list", got)
	}
}

// TestAddressSet_NullVsEmpty pins null and empty apart for the SQL round trip,
// the same contract uu.IDSet has. AddressSet.Value already got this right; the
// test exists so a future refactor through Sorted() (which is nil for an empty
// set, like uu.IDSet.Sorted is) cannot silently collapse an empty set
// into NULL again.
func TestAddressSet_NullVsEmpty(t *testing.T) {
	cases := []struct {
		name  string
		set   AddressSet
		value driver.Value
	}{
		{name: "nil is NULL", set: nil, value: nil},
		{name: "empty is the empty array", set: MakeAddressSet(), value: "{}"},
		{name: "populated is an array", set: MakeAddressSet("a@example.com"), value: `{"a@example.com"}`},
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
			var back AddressSet
			if err := back.Scan(got); err != nil {
				t.Fatalf("Scan(%#v) returned %v", got, err)
			}
			// Scan(nil) yields a nil map, which is what makes NULL and the
			// empty array distinguishable across the round trip.
			if (back == nil) != (tt.set == nil) {
				t.Errorf("Scan(Value()) nilness = %t, want %t", back == nil, tt.set == nil)
			}
			if !back.Equal(tt.set) {
				t.Errorf("Scan(Value()) = %s, want %s", back, tt.set)
			}
		})
	}
}

func TestAddressSet_ContainsAny(t *testing.T) {
	set := MakeAddressSet("a@example.com", "b@example.com")
	if !set.ContainsAny("x@example.com", "b@example.com") {
		t.Error("ContainsAny of an overlapping list = false, want true")
	}
	if set.ContainsAny("x@example.com") {
		t.Error("ContainsAny of a disjoint list = true, want false")
	}
	if set.ContainsAny() {
		t.Error("ContainsAny() without addresses = true, want false")
	}
	if AddressSet(nil).ContainsAny("a@example.com") {
		t.Error("ContainsAny on a nil set = true, want false")
	}
}

// TestAddressSet_Normalized_DoesNotAliasReceiver covers an aliasing bug an
// adversarial review found: Normalized returned the receiver itself for an
// empty set, so writing to the "normalized copy" wrote through to the original.
// For a non-empty set it always returned a fresh map, which made the behaviour
// inconsistent and unpredictable rather than merely surprising.
func TestAddressSet_Normalized_DoesNotAliasReceiver(t *testing.T) {
	empty := MakeAddressSet()
	norm, err := empty.Normalized()
	if err != nil {
		t.Fatalf("Normalized returned %v", err)
	}
	norm.Add("x@example.com")
	if empty.Len() != 0 {
		t.Errorf("writing to Normalized() of an empty set changed the original to %v", empty.Sorted())
	}

	// A nil set stays nil, so it keeps meaning SQL NULL.
	if got, err := AddressSet(nil).Normalized(); err != nil || got != nil {
		t.Errorf("Normalized() of a nil set = %v, %v, want nil, nil", got, err)
	}
}

// A set keeps its addresses as given in every format, so that two
// spellings of the same address stay two elements: normalizing could
// merge them, and the set would read back with fewer elements than it
// was written with. Normalizing is explicit with Normalized and
// NormalizedAddressList.
func TestAddressSet_RoundTripsKeepSpellings(t *testing.T) {
	set := MakeAddressSet("John@Example.com", "john@example.com", `"Doe, John" <doe@example.com>`)

	t.Run("SQL", func(t *testing.T) {
		v, err := set.Value()
		require.NoError(t, err)
		var got AddressSet
		require.NoError(t, got.Scan(v))
		assert.Equal(t, set, got)
	})
	t.Run("JSON", func(t *testing.T) {
		data, err := json.Marshal(set)
		require.NoError(t, err)
		var got AddressSet
		require.NoError(t, json.Unmarshal(data, &got))
		assert.Equal(t, set, got)
	})
	t.Run("text", func(t *testing.T) {
		text, err := set.MarshalText()
		require.NoError(t, err)
		assert.Equal(t, `"Doe, John" <doe@example.com>, John@Example.com, john@example.com`, string(text))
		var got AddressSet
		require.NoError(t, got.UnmarshalText(text))
		assert.Equal(t, set, got)
	})
	t.Run("XML", func(t *testing.T) {
		type doc struct {
			XMLName xml.Name   `xml:"doc"`
			To      AddressSet `xml:"to"`
			Cc      AddressSet `xml:"cc,attr"`
		}
		data, err := xml.Marshal(doc{To: set, Cc: set})
		require.NoError(t, err)
		var got doc
		require.NoError(t, xml.Unmarshal(data, &got))
		assert.Equal(t, set, got.To)
		assert.Equal(t, set, got.Cc)
	})

	norm, err := set.NormalizedAddressList()
	require.NoError(t, err)
	assert.Equal(t, AddressList(`"Doe, John" <doe@example.com>, john@example.com`), norm, "normalizing merges the two spellings")
}

// MarshalText writes the keys as stored as an address list. A key that
// SplitAddressList would not read back unchanged, including surrounding
// whitespace, is an error. An invalid address that is one list entry is
// written as stored.
func TestAddressSet_MarshalText(t *testing.T) {
	text, err := MakeAddressSet("a@example.com", "b@example.com").MarshalText()
	require.NoError(t, err)
	assert.Equal(t, "a@example.com, b@example.com", string(text))

	_, err = MakeAddressSet(" a@example.com", "b@example.com\t").MarshalText()
	assert.Error(t, err, "padding would not read back as the same keys")

	text, err = MakeAddressSet("a@example.com", "not an address").MarshalText()
	require.NoError(t, err)
	assert.Equal(t, "a@example.com, not an address", string(text))

	_, err = MakeAddressSet("a@example.com", "").MarshalText()
	assert.Error(t, err, "an empty key is not one list entry")

	// The commas of an unquoted display name read back as one entry
	text, err = MakeAddressSet("a@example.com", "Doe, John <john@example.com>").MarshalText()
	require.NoError(t, err)
	var back AddressSet
	require.NoError(t, back.UnmarshalText(text))
	assert.Equal(t, MakeAddressSet("a@example.com", "Doe, John <john@example.com>"), back)

	// A valid address with an angle bracket that isn't closed reads back
	// alone, but in the joined list the bracket swallows the entries after
	// it, so the set is refused instead of reading back with one entry
	require.NoError(t, Address("Doe <doe@example.com").Validate())
	_, err = MakeAddressSet("Doe <doe@example.com", "b@example.com").MarshalText()
	assert.ErrorContains(t, err, "would not read back")

	text, err = AddressSet(nil).MarshalText()
	require.NoError(t, err)
	assert.Equal(t, "", string(text))
	text, err = MakeAddressSet().MarshalText()
	require.NoError(t, err)
	assert.Equal(t, "", string(text))

	var set AddressSet
	require.NoError(t, set.UnmarshalText([]byte(`"Doe, John" <john@example.com>, a@example.com`)))
	assert.Equal(t, MakeAddressSet(`"Doe, John" <john@example.com>`, "a@example.com"), set)
	require.NoError(t, set.UnmarshalText(nil))
	assert.Nil(t, set, "empty text is the nil set")
	// A list of only separators has no entries, so it is the nil set too,
	// which Value writes as NULL instead of the empty array
	require.NoError(t, set.UnmarshalText([]byte(" , ,")))
	assert.Nil(t, set, "text of only separators is the nil set")
	require.NoError(t, set.Scan(","))
	assert.Nil(t, set, "Scan of only separators is the nil set")
}

func TestAddressSet_MarshalXMLAttr(t *testing.T) {
	xmlattrtest.NilPointer(t, AddressSet(nil), MakeAddressSet(), MakeAddressSet("b@example.com", `"Doe, John" <john@example.com>`))
}

// UnmarshalJSON reads the JSON array that MarshalJSON writes, the object
// with the addresses as keys that MarshalJSON wrote before, and a string
// with an address list, so that stored JSON of every version can be read.
func TestAddressSet_UnmarshalJSONShapes(t *testing.T) {
	want := MakeAddressSet("a@example.com", "B@Example.com")
	for _, data := range []string{
		`["a@example.com", "B@Example.com"]`,
		`{"a@example.com": {}, "B@Example.com": {}}`,
		`"a@example.com, B@Example.com"`,
	} {
		var set AddressSet
		require.NoError(t, json.Unmarshal([]byte(data), &set), data)
		assert.Equal(t, want, set, data)
	}

	for data, want := range map[string]AddressSet{`null`: nil, `""`: nil, `[]`: {}, `{}`: {}} {
		set := MakeAddressSet("previous@example.com")
		require.NoError(t, json.Unmarshal([]byte(data), &set), data)
		assert.Equal(t, want, set, data)
	}

	for _, data := range []string{`123`, `true`, `[1]`} {
		var set AddressSet
		assert.Error(t, json.Unmarshal([]byte(data), &set), data)
	}
}

func TestAddressSet_EdgeCases(t *testing.T) {
	// NormalizedAddressList propagates validation errors.
	_, err := MakeAddressSet("not-an-address").NormalizedAddressList()
	assert.Error(t, err)

	// Open quote and open comment in an entry are detected when marshaling text.
	_, err = MakeAddressSet(`"unclosed <a@example.com>`, "b@example.com").MarshalText()
	assert.ErrorContains(t, err, "would not read back")

	_, err = MakeAddressSet(`(unclosed <a@example.com>`, "b@example.com").MarshalText()
	assert.ErrorContains(t, err, "would not read back")

	// Custom ~string error paths for generic set constructors.
	type customString string
	_, err = NormalizedAddressSet(customString("not-an-address"))
	assert.Error(t, err)
	_, err = NormalizedAddressPartSet(customString("not-an-address"))
	assert.Error(t, err)
}
