package uu

import (
	"bytes"
	"crypto/md5"  //#nosec G501 -- Needed for standard conform IDv3
	"crypto/sha1" //#nosec G505 -- Needed for standard conform IDv5
	"database/sql/driver"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"hash"
	"strings"
	"sync"
	"time"

	"github.com/invopop/jsonschema"

	"github.com/domonda/go-types/internal"
)

// The nil UUID is special form of UUID that is specified to have all
// 128 bits set to zero: "00000000-0000-0000-0000-000000000000"
var IDNil ID

// ID is a UUID representation compliant with the specification
// described in RFC 9562, which obsoletes RFC 4122.
type ID [16]byte

// IDv1 returns a version 1 ID based on current timestamp and MAC address.
func IDv1() (id ID) {
	timeNow, clockSeq, hardwareAddr := getStorage()

	binary.BigEndian.PutUint32(id[0:], uint32(timeNow))     //#nosec G115 -- integer conversion OK
	binary.BigEndian.PutUint16(id[4:], uint16(timeNow>>32)) //#nosec G115 -- integer conversion OK
	binary.BigEndian.PutUint16(id[6:], uint16(timeNow>>48)) //#nosec G115 -- integer conversion OK
	binary.BigEndian.PutUint16(id[8:], clockSeq)

	copy(id[10:], hardwareAddr)

	id.SetVersion(1)
	id.SetVariant()

	return id
}

// IDv2 returns a version 2 DCE Security UUID based on POSIX UID/GID.
func IDv2(domain byte) (id ID) {
	timeNow, clockSeq, hardwareAddr := getStorage()

	switch domain {
	case IDDomainPerson:
		binary.BigEndian.PutUint32(id[0:], posixUID)
	case IDDomainGroup:
		binary.BigEndian.PutUint32(id[0:], posixGID)
	}

	binary.BigEndian.PutUint16(id[4:], uint16(timeNow>>32)) //#nosec G115 -- integer conversion OK
	binary.BigEndian.PutUint16(id[6:], uint16(timeNow>>48)) //#nosec G115 -- integer conversion OK
	binary.BigEndian.PutUint16(id[8:], clockSeq)
	id[9] = domain

	copy(id[10:], hardwareAddr)

	id.SetVersion(2)
	id.SetVariant()

	return id
}

// IDv3 returns a version 3 UUID based on MD5 hash of the namespace UUID and name.
func IDv3(namespace ID, data []byte) ID {
	//#nosec G401 -- MD5 is needed for standard conformity
	return IDHash(md5.New(), namespace, data, 3)
}

// IDv4 returns a version 4 random generated UUID.
func IDv4() (id ID) {
	safeRandom(id[:])
	id.SetVersion(4)
	id.SetVariant()
	return id
}

// IDv5 returns a version 5 UUID based on SHA-1 hash of the namespace UUID and data.
func IDv5(namespace ID, data []byte) ID {
	//#nosec G401 -- SHA1 is needed for standard conformity
	return IDHash(sha1.New(), namespace, data, 5)
}

// IDHash returns a UUID based on hashing of namespace UUID and data within that namespace.
func IDHash(h hash.Hash, namespace ID, data []byte, version int) (id ID) {
	h.Reset()
	h.Write(namespace[:])
	h.Write(data)
	copy(id[:], h.Sum(nil))
	id.SetVersion(version)
	id.SetVariant()
	return id
}

// IDv7 returns a version 7 ID with the first 48 bits
// containing a sortable timestamp and random
// data after the version and variant information.
func IDv7() ID {
	return IDv7WithTime(time.Now())
}

// IDv7WithTime returns a version 7 ID with the first 48 bits
// containing a sortable timestamp created from the passed time
// and random data after the version and variant information.
//
// The timestamp is the big-endian Unix Epoch in milliseconds
// as specified by RFC 9562, so IDs sort by time as bytes and strings.
// Note that the precision is only milliseconds.
//
// See [ID.V7Time] for the reverse operation.
func IDv7WithTime(t time.Time) ID {
	var id ID
	// Shift the lower 48 bits of the timestamp into the first 6 bytes
	binary.BigEndian.PutUint64(id[0:8], uint64(t.UnixMilli())<<16) //#nosec G115 -- integer conversion OK, only 48 bits used
	safeRandom(id[6:])
	id.SetVersion(7)
	id.SetVariant()
	return id
}

// V7Time returns the timestamp of a version 7 UUID and true.
// If the UUID is not a version 7 UUID, a zero time and false are returned.
//
// The timestamp is read as the big-endian Unix Epoch in milliseconds
// from the first 48 bits as specified by RFC 9562.
// Note that the precision is only milliseconds.
//
// See [IDv7WithTime] for the reverse operation.
func (id ID) V7Time() (t time.Time, ok bool) {
	if id.Version() != 7 {
		return time.Time{}, false
	}
	unixMilli := binary.BigEndian.Uint64(id[0:8]) >> 16
	return time.UnixMilli(int64(unixMilli)), true //#nosec G115 -- integer conversion OK, only 48 bits
}

// IDv7Deterministic returns a version 7 ID with
// the first 48 bits containing passed unixMilli timestamp
// in big-endian byte order as specified by RFC 9562
// and no random data.
//
// Intended for generating deterministic UUIDs for testing,
// see also IDv7DeterministicFunc.
func IDv7Deterministic(unixMilli int64) ID {
	var id ID
	// Shift the lower 48 bits of the timestamp into the first 6 bytes
	binary.BigEndian.PutUint64(id[0:8], uint64(unixMilli)<<16) //#nosec G115 -- integer conversion OK, only 48 bits used
	id.SetVersion(7)
	id.SetVariant()
	return id
}

// IDv7DeterministicFunc returns a function that generates
// deterministic version 7 UUIDs starting at the passed Unix Epoch
// in milliseconds and counting up from there for every
// call of the returned function.
//
// The returned function is safe for concurrent use.
func IDv7DeterministicFunc(startAtUnixMilli int64) func() ID {
	series := &v7Series{next: startAtUnixMilli}
	return func() ID {
		return series.nextID()
	}
}

type v7Series struct {
	next  int64
	mutex sync.Mutex
}

func (d *v7Series) nextID() ID {
	d.mutex.Lock()
	id := IDv7Deterministic(d.next)
	d.next++
	d.mutex.Unlock()
	return id
}

// IDFromBytes parses a byte slice as UUID supporting multiple formats:
//
// Binary format (16 bytes):
//   - Raw 16-byte UUID representation
//
// String formats (after removing optional surrounding quotes "" or braces {}):
//   - 22 bytes: Base64 URL encoding without padding (e.g., "abcdefghijklmnopqrstuv")
//   - 32 bytes: Hex encoding without dashes (e.g., "6ba7b8109dad11d180b400c04fd430c8")
//   - 36 bytes: Standard dashed format (e.g., "6ba7b810-9dad-11d1-80b4-00c04fd430c8")
//   - URN format: "urn:uuid:" prefix followed by 36-byte dashed format
//
// The function automatically strips surrounding double quotes or braces before parsing.
func IDFromBytes(b []byte) (ID, error) {
	if len(b) < 16 {
		return IDNil, fmt.Errorf("invalid UUID length %d: %q", len(b), b)
	}
	if len(b) == 16 {
		var id ID
		copy(id[:], b)
		return id, nil
	}

	if bytes.HasPrefix(b, []byte("urn:uuid:")) {
		text := b[9:]
		if len(text) != 36 {
			return IDNil, fmt.Errorf("invalid UUID length %d: %q", len(text), b)
		}
		return parseDashedFormat(text, b)
	}

	text := b
	if text[0] == '"' && text[len(text)-1] == '"' {
		text = text[1 : len(text)-1]
	}
	if text[0] == '{' && text[len(text)-1] == '}' {
		text = text[1 : len(text)-1]
	}

	switch len(text) {
	case 22:
		var id ID
		_, err := base64.RawURLEncoding.Decode(id[:], text)
		if err != nil {
			return IDNil, fmt.Errorf("base64 decoding error of UUID string %q: %w", b, err)
		}
		return id, nil

	case 32:
		var id ID
		_, err := hex.Decode(id[:], text)
		if err != nil {
			return IDNil, fmt.Errorf("hex decoding error of UUID string %q: %w", b, err)
		}
		return id, nil

	case 36:
		return parseDashedFormat(text, b)

	default:
		return IDNil, fmt.Errorf("invalid UUID length %d: %q", len(text), b)
	}
}

// IDFromBytesOrNil parses a byte slice as UUID supporting multiple formats.
// Same behavior as IDFromBytes, but returns IDNil on error instead of returning an error.
//
// Supports all formats documented in IDFromBytes:
//   - Binary format (16 bytes)
//   - Base64 URL encoding (22 bytes)
//   - Hex without dashes (32 bytes)
//   - Standard dashed format (36 bytes)
//   - URN format with "urn:uuid:" prefix
//   - Optional surrounding quotes "" or braces {}
func IDFromBytesOrNil(s []byte) ID {
	id, err := IDFromBytes(s)
	if err != nil {
		return IDNil
	}
	return id
}

// IDFromString parses a string as UUID supporting multiple formats:
//
// After removing optional surrounding quotes "" or braces {}:
//   - 22 characters: Base64 URL encoding without padding (e.g., "abcdefghijklmnopqrstuv")
//   - 32 characters: Hex encoding without dashes (e.g., "6ba7b8109dad11d180b400c04fd430c8")
//   - 36 characters: Standard dashed format (e.g., "6ba7b810-9dad-11d1-80b4-00c04fd430c8")
//   - URN format: "urn:uuid:" prefix followed by 36-character dashed format
//
// Examples of valid inputs:
//   - "6ba7b8109dad11d180b400c04fd430c8" (hex without dashes)
//   - "6ba7b810-9dad-11d1-80b4-00c04fd430c8" (standard dashed)
//   - "{6ba7b810-9dad-11d1-80b4-00c04fd430c8}" (braces with dashed)
//   - "\"6ba7b810-9dad-11d1-80b4-00c04fd430c8\"" (quoted dashed)
//   - "urn:uuid:6ba7b810-9dad-11d1-80b4-00c04fd430c8" (URN format)
//   - "a3fW6RxSR_amqRvJxqIi2g" (base64 URL encoding)
//
// The function automatically strips surrounding double quotes or braces before parsing.
func IDFromString[S ~string](str S) (ID, error) {
	// Check string length upfront because IDFromBytes parses
	// 16 bytes as binary representation, which is not valid for strings.
	if len(str) < 22 {
		return IDNil, fmt.Errorf("invalid UUID length %d: %q", len(str), string(str))
	}
	// A specialized string implementation would not be faster
	// because the Hex and Base64 parsing functions require []byte anyways
	return IDFromBytes([]byte(str))
}

// IDFromStringOrNil parses a string as UUID supporting multiple formats,
// or returns IDNil in case of a parsing error.
//
// Supports all formats documented in IDFromString:
//   - 22 characters: Base64 URL encoding without padding
//   - 32 characters: Hex encoding without dashes
//   - 36 characters: Standard dashed format
//   - URN format: "urn:uuid:" prefix followed by dashed format
//   - Optional surrounding quotes "" or braces {}
func IDFromStringOrNil[S ~string](str S) ID {
	id, err := IDFromString(str)
	if err != nil {
		return IDNil
	}
	return id
}

// IDMustFromString parses a string as UUID supporting multiple formats.
// Panics if there is an error.
//
// Supports all formats documented in IDFromString:
//   - 22 characters: Base64 URL encoding without padding
//   - 32 characters: Hex encoding without dashes
//   - 36 characters: Standard dashed format
//   - URN format: "urn:uuid:" prefix followed by dashed format
//   - Optional surrounding quotes "" or braces {}
func IDMustFromString[S ~string](str S) ID {
	id, err := IDFromString(str)
	if err != nil {
		panic(err)
	}
	return id
}

// IDFromPtr returns the dereferenced value of ptr,
// or defaultVal if ptr is nil.
func IDFromPtr(ptr *ID, defaultVal ID) ID {
	if ptr == nil {
		return defaultVal
	}
	return *ptr
}

// IDFromAny converts val to an ID or returns an error
// if the conversion is not possible or the ID is not valid.
//
// Supported types:
//   - string: parsed using IDFromString (supports all format variations) and validated
//   - []byte: parsed using IDFromBytes (supports all format variations) and validated
//   - ID, NullableID, [16]byte: validated and converted
//   - nil: returns IDNil with ErrNilID
//
// For string and []byte inputs, supports:
//   - Binary format (16 bytes for []byte only)
//   - Base64 URL encoding (22 chars/bytes)
//   - Hex without dashes (32 chars/bytes)
//   - Standard dashed format (36 chars/bytes)
//   - URN format with "urn:uuid:" prefix
//   - Optional surrounding quotes "" or braces {}
func IDFromAny(val any) (ID, error) {
	switch x := val.(type) {
	case string:
		id, err := IDFromString(x)
		if err != nil {
			return IDNil, err
		}
		return id, id.Validate()
	case []byte:
		id, err := IDFromBytes(x)
		if err != nil {
			return IDNil, err
		}
		return id, id.Validate()
	case ID:
		return x, x.Validate()
	case NullableID:
		return ID(x), ID(x).Validate()
	case [16]byte:
		return ID(x), ID(x).Validate()
	case nil:
		return IDNil, ErrNilID
	default:
		return IDNil, fmt.Errorf("uu.IDFromAny type not supported: %T", val)
	}
}

// IDSource is a type constraint that covers all types that can be converted
// to an ID by the generic IDFrom, IDMust, and related functions.
type IDSource interface {
	string | []byte | ID | NullableID | [16]byte
}

// IDFrom converts val to an ID or returns IDNil
// if the conversion is not possible.
// The returned ID is not validated.
//
// Supported types (via IDSource constraint):
//   - string: parsed using IDFromStringOrNil (supports all format variations)
//   - []byte: parsed using IDFromBytesOrNil (supports all format variations)
//   - ID, NullableID, [16]byte: directly converted
//
// For string and []byte inputs, supports:
//   - Binary format (16 bytes for []byte only)
//   - Base64 URL encoding (22 chars/bytes)
//   - Hex without dashes (32 chars/bytes)
//   - Standard dashed format (36 chars/bytes)
//   - URN format with "urn:uuid:" prefix
//   - Optional surrounding quotes "" or braces {}
func IDFrom[T IDSource](val T) ID {
	switch x := any(val).(type) {
	case string:
		return IDFromStringOrNil(x)
	case []byte:
		return IDFromBytesOrNil(x)
	case ID:
		return x
	case NullableID:
		return ID(x)
	case [16]byte:
		return ID(x)
	default:
		return IDNil
	}
}

// IDMust converts val to an ID or panics
// if the conversion is not possible or the ID is not valid.
//
// Supported types (via IDSource constraint):
//   - string: parsed using IDFromString (supports all format variations) and validated
//   - []byte: parsed using IDFromBytes (supports all format variations) and validated
//   - ID, NullableID, [16]byte: validated and converted
//
// For string and []byte inputs, supports:
//   - Binary format (16 bytes for []byte only)
//   - Base64 URL encoding (22 chars/bytes)
//   - Hex without dashes (32 chars/bytes)
//   - Standard dashed format (36 chars/bytes)
//   - URN format with "urn:uuid:" prefix
//   - Optional surrounding quotes "" or braces {}
func IDMust[T IDSource](val T) ID {
	switch x := any(val).(type) {
	case string:
		id, err := IDFromString(x)
		if err != nil {
			panic(err)
		}
		if err := id.Validate(); err != nil {
			panic(err)
		}
		return id
	case []byte:
		id, err := IDFromBytes(x)
		if err != nil {
			panic(err)
		}
		if err := id.Validate(); err != nil {
			panic(err)
		}
		return id
	case ID:
		if err := x.Validate(); err != nil {
			panic(err)
		}
		return x
	case NullableID:
		if err := x.Validate(); err != nil {
			panic(err)
		}
		return ID(x)
	case [16]byte:
		if err := ID(x).Validate(); err != nil {
			panic(err)
		}
		return ID(x)
	default:
		panic(fmt.Errorf("uu.IDMust type not supported: %T", val))
	}
}

// Version returns algorithm version used to generate UUID.
func (id ID) Version() int {
	return int(id[6] >> 4)
}

// Variant returns an ID layout variant or IDVariantInvalid if unknown.
func (id ID) Variant() int {
	switch {
	case (id[8] & 0x80) == 0x00:
		return IDVariantNCS
	case (id[8]&0xc0)|0x80 == 0x80:
		return IDVariantRFC4122
	case (id[8]&0xe0)|0xc0 == 0xc0:
		return IDVariantMicrosoft
	}
	return IDVariantInvalid
}

// Valid returns if Variant and Version of this UUID are supported.
// A Nil UUID is not valid.
func (id ID) Valid() bool {
	v := id.Version()
	return v >= 1 && v <= 8 && id.Variant() != IDVariantInvalid
}

// Validate returns an error if the Variant and Version of this UUID are not supported.
// A Nil UUID is not valid.
func (id ID) Validate() error {
	if id.IsNil() {
		return ErrNilID
	}
	if v := id.Version(); v < 1 || v > 8 {
		return ErrInvalidVersion(v)
	}
	if id.Variant() == IDVariantInvalid {
		return ErrInvalidVariant
	}
	return nil
}

// IsNil returns if the id is the Nil UUID value (all zeros)
func (id ID) IsNil() bool {
	return id == IDNil
}

// IsZero returns if the id is the Nil UUID value (all zeros)
func (id ID) IsZero() bool {
	return id == IDNil
}

// IsNotNil returns if the id is not the Nil UUID value (all zeros)
func (id ID) IsNotNil() bool {
	return id != IDNil
}

// Nullable returns the ID as NullableID
func (id ID) Nullable() NullableID {
	return NullableID(id)
}

// Bytes returns bytes slice representation of UUID.
func (id ID) Bytes() []byte {
	return id[:]
}

// StringBytes returns the canonical string representation of the UUID as byte slice:
// xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx
func (id ID) StringBytes() []byte {
	b := make([]byte, 36)

	hex.Encode(b[0:8], id[0:4])
	b[8] = dash
	hex.Encode(b[9:13], id[4:6])
	b[13] = dash
	hex.Encode(b[14:18], id[6:8])
	b[18] = dash
	hex.Encode(b[19:23], id[8:10])
	b[23] = dash
	hex.Encode(b[24:36], id[10:16])

	return b
}

// String returns the canonical string representation of the UUID:
//
//	xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx
//
// String implements the fmt.Stringer interface.
func (id ID) String() string {
	b := make([]byte, 36)

	hex.Encode(b[0:8], id[0:4])
	b[8] = dash
	hex.Encode(b[9:13], id[4:6])
	b[13] = dash
	hex.Encode(b[14:18], id[6:8])
	b[18] = dash
	hex.Encode(b[19:23], id[8:10])
	b[23] = dash
	hex.Encode(b[24:36], id[10:16])

	return string(b)
}

// StringUpper returns the upper case version
// of the canonical string format:
//
//	XXXXXXXX-XXXX-XXXX-XXXX-XXXXXXXXXXXX
func (id ID) StringUpper() string {
	return strings.ToUpper(id.String())
}

// GoString returns a pseudo Go literal for the ID in the format:
//
//	uu.IDFrom(`xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx`)
func (id ID) GoString() string {
	return "uu.IDFrom(`" + id.String() + "`)"
}

// PrettyString implements the pretty.Stringer interface
// returning the ID in the format xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx.
func (id ID) PrettyString() string {
	return id.String()
}

// Hex returns the hex representation without dashes of the UUID
// The returned string is always 32 characters long.
func (id ID) Hex() string {
	return hex.EncodeToString(id[:])
}

// Base64 returns the unpadded base64 URL encoding of the UUID.
// The returned string is always 22 characters long.
func (id ID) Base64() string {
	return base64.RawURLEncoding.EncodeToString(id[:])
}

// SetVersion sets version bits.
func (id *ID) SetVersion(v int) {
	id[6] = (id[6] & 0x0f) | byte(v<<4) //#nosec G115
}

// SetVariant sets variant bits as described in RFC 4122.
func (id *ID) SetVariant() {
	id[8] = (id[8] & 0xbf) | 0x80
}

// MarshalText implements the encoding.TextMarshaler interface.
// The encoding is the same as returned by String.
func (id ID) MarshalText() (text []byte, err error) {
	return id.StringBytes(), nil
}

// MarshalXMLAttr implements encoding/xml.MarshalerAttr by writing the
// text of MarshalText, and no attribute for a nil pointer, because
// encoding/xml calls MarshalText through a nil pointer attribute field
// and panics.
func (id *ID) MarshalXMLAttr(name xml.Name) (xml.Attr, error) {
	return internal.MarshalXMLAttrText(id, name)
}

// UnmarshalText implements the encoding.TextUnmarshaler interface.
// Supports the same text formats as IDFromString.
// The raw 16-byte binary format of IDFromBytes is not text
// and returns an error, use UnmarshalBinary for it.
//
// String formats (after removing optional surrounding quotes "" or braces {}):
//   - 22 bytes: Base64 URL encoding without padding (e.g., "abcdefghijklmnopqrstuv")
//   - 32 bytes: Hex encoding without dashes (e.g., "6ba7b8109dad11d180b400c04fd430c8")
//   - 36 bytes: Standard dashed format (e.g., "6ba7b810-9dad-11d1-80b4-00c04fd430c8")
//   - URN format: "urn:uuid:" prefix followed by 36-byte dashed format
//
// Examples of valid inputs:
//   - `6ba7b8109dad11d180b400c04fd430c8` (hex without dashes)
//   - `6ba7b810-9dad-11d1-80b4-00c04fd430c8` (standard dashed)
//   - `{6ba7b810-9dad-11d1-80b4-00c04fd430c8}` (braces with dashed)
//   - `"6ba7b810-9dad-11d1-80b4-00c04fd430c8"` (quoted dashed)
//   - `urn:uuid:6ba7b810-9dad-11d1-80b4-00c04fd430c8` (URN format)
//   - `a3fW6RxSR_amqRvJxqIi2g` (base64 URL encoding)
//
// The function automatically strips surrounding double quotes or braces before parsing.
func (id *ID) UnmarshalText(text []byte) (err error) {
	// Check the length like IDFromString because IDFromBytes
	// parses 16 bytes as binary representation, which is not text.
	if len(text) < 22 {
		return fmt.Errorf("invalid UUID length %d: %q", len(text), text)
	}
	newID, err := IDFromBytes(text)
	if err != nil {
		return err
	}
	*id = newID
	return nil
}

// MarshalBinary implements the encoding.BinaryMarshaler interface.
func (id ID) MarshalBinary() (data []byte, err error) {
	return id[:], nil
}

// UnmarshalBinary implements the encoding.BinaryUnmarshaler interface.
// It will return error if the slice isn't 16 bytes long,
// but does not check the validity of the UUID.
func (id *ID) UnmarshalBinary(data []byte) (err error) {
	if len(data) != 16 {
		return fmt.Errorf("uu.ID must be exactly 16 bytes long, got %d bytes", len(data))
	}
	copy(id[:], data)
	return nil
}

// Value implements the driver.Valuer interface.
func (id ID) Value() (driver.Value, error) {
	return id.String(), nil
}

// Scan implements the sql.Scanner interface.
// A 16-byte slice is handled by UnmarshalBinary, while
// a longer byte slice or a string is handled by UnmarshalText.
func (id *ID) Scan(src any) error {
	switch src := src.(type) {
	case []byte:
		if len(src) == 16 {
			return id.UnmarshalBinary(src)
		}
		return id.UnmarshalText(src)

	case string:
		return id.UnmarshalText([]byte(src))
	}

	return fmt.Errorf("cannot convert %T to uu.ID", src)
}

// JSONSchema returns the JSON schema for ID as a string with format "uuid".
func (ID) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Title:  "UUID",
		Type:   "string",
		Format: "uuid",
	}
}

// Returns UUID v1/v2 storage state.
// Returns epoch timestamp, clock sequence, and hardware address.
func getStorage() (uint64, uint16, []byte) {
	storageOnce.Do(initStorage)

	storageMutex.Lock()
	defer storageMutex.Unlock()

	timeNow := epochFunc()
	// Clock changed backwards since last UUID generation.
	// Should increase clock sequence.
	if timeNow <= lastTime {
		clockSequence++
	}
	lastTime = timeNow

	return timeNow, clockSequence, hardwareAddr[:]
}

// Less returns true if the 128 bit unsigned integer value
// of the id is less than the passed rhs.
//
// The bytes are interpreted big-endian like in the canonical
// string format, so the order is the same as comparing the bytes
// with [bytes.Compare] or the strings returned by [ID.String].
func (id ID) Less(rhs ID) bool {
	return bytes.Compare(id[:], rhs[:]) < 0
}

func parseDashedFormat(text, original []byte) (newID ID, err error) {
	if text[8] != '-' || text[13] != '-' || text[18] != '-' || text[23] != '-' {
		return IDNil, fmt.Errorf("invalid UUID string format: %q", original)
	}

	_, err = hex.Decode(newID[0:4], text[0:8])
	if err != nil {
		return IDNil, fmt.Errorf("uu.ID string %q hex decoding error: %w", original, err)
	}
	_, err = hex.Decode(newID[4:6], text[9:13])
	if err != nil {
		return IDNil, fmt.Errorf("uu.ID string %q hex decoding error: %w", original, err)
	}
	_, err = hex.Decode(newID[6:8], text[14:18])
	if err != nil {
		return IDNil, fmt.Errorf("uu.ID string %q hex decoding error: %w", original, err)
	}
	_, err = hex.Decode(newID[8:10], text[19:23])
	if err != nil {
		return IDNil, fmt.Errorf("uu.ID string %q hex decoding error: %w", original, err)
	}
	_, err = hex.Decode(newID[10:16], text[24:36])
	if err != nil {
		return IDNil, fmt.Errorf("uu.ID string %q hex decoding error: %w", original, err)
	}

	return newID, nil
}
