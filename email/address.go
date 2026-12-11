package email

import (
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"mime"
	"net/mail"
	"strings"
	"unicode/utf8"

	"github.com/invopop/jsonschema"

	"github.com/domonda/go-types"
	"github.com/domonda/go-types/internal"
	"github.com/domonda/go-types/strutil"
)

// Compile-time check that Address implements types.NormalizableValidator[Address]
var _ types.NormalizableValidator[Address] = Address("")

// Address represents a non-normalized email address string that may contain
// an optional display name part before the mandatory email address part.
// Examples: "user@example.com", "John Doe <john@example.com>"
//
// Scan, UnmarshalJSON, UnmarshalXML, Value, MarshalJSON, MarshalText and
// ScanString without validate trim surrounding whitespace. A blank address
// is "". An invalid address is kept after that trim, without an error, and
// is written back: the address part is not lowercased and a display name
// is not rewritten. Value writes SQL NULL for a blank address. ScanString
// with validate stores the normalized address or returns the error of
// Normalized. fmt prints the address as stored. Address has no
// UnmarshalText, so encoding/json reads and writes the keys of a
// map[Address]V as given. See "Reading and writing values" in the README
// of the module.
type Address string

// AddressFrom creates an Address from a parsed mail.Address.
// If the address has no name part, returns just the address.
// If the address has a name part, returns the name as quoted string
// followed by the address within angle brackets like mail.Address.String,
// with quotes and backslashes escaped as quoted-pairs like `"Say \"Hi\""`,
// but a non-ASCII name is kept as UTF-8 instead of being RFC 2047 encoded,
// so that the Address stays readable in JSON and databases, and runes
// that are not graphic are removed from the name, like control characters
// that would break a header line. A local part is quoted if net/mail or
// ParseAddress can't read it unquoted, like "a b"@example.com, and an
// address without name with a quoted local part with an angle bracket is
// written within angle brackets, see addrSpecAlone.
// A name containing "=?" is quoted with every =? written as `=\?`, see
// quoteName, which Validate refuses if Python's email package reads an
// encoded-word in it after writing the name again that the parser can't
// decode or that decodes to an address or another encoded-word.
// Use mail.Address.String to format an address for a message header.
func AddressFrom(addr *mail.Address) Address {
	if addr == nil {
		return ""
	}
	// The name is cleaned like by ParseAddress,
	// so that the result parses back to the same address
	name := cleanName(addr.Name)
	if name == "" {
		// Without name just return the address part.
		// mail.Address.String always puts the address part
		// within angle brackets which is only needed
		// if there is also a name part.
		return Address(addrSpecAlone(addr))
	}
	return Address(quoteName(name) + " <" + addrSpec(addr) + ">")
}

// quoteName returns name as quoted string like quoteString, with every
// "=?" written as `=\?`, so that the quoted string holds no RFC 2047
// encoded-word, which ParseAddress and Python's email package decode also
// within quotes, but not one with an escaped =?: the name "=?utf-8?q?x?="
// reads back unchanged instead of as "x", and normalizing it again gives
// the same address. It was written as B encoded-word, whose text Python
// writes unencoded and unquoted when it writes the header, so that the
// name "=? x@evil.com" became the address `"=? x"@evil.com`. Python writes
// the quoted string again without the backslash, so that the =? starts an
// encoded-word once the message is read again, so ParseAddress refuses
// a name with an =? at the start of a word that it can't decode, like
// "=? x@evil.com", or that decodes to ASCII with an @ or another
// encoded-word, see readEncodedWords: AddressFrom writes such a name in
// an Address that Validate refuses, and Normalized refuses it before.
func quoteName(name string) string {
	return strings.ReplaceAll(quoteString(name), "=?", `=\?`)
}

// addrSpecAlone returns addrSpec of addr for an address without name,
// within angle brackets if it has a quoted local part with an angle
// bracket: the parser reads the text before such an angle bracket as
// display name, `"<a@b.com>"@example.com` as the address a@b.com with the
// display name `"`, but `<"<a@b.com>"@example.com>` as the address
// <a@b.com>@example.com, so that normalizing it again gives the same
// address.
func addrSpecAlone(addr *mail.Address) string {
	spec := addrSpec(addr)
	if strings.HasPrefix(spec, `"`) && strings.Contains(spec, "<") {
		return "<" + spec + ">"
	}
	return spec
}

// addrSpec returns the address part of addr (local-part@domain)
// formatted like mail.Address.String, which quotes a local part
// that needs quoting, like "a b"@example.com, but without angle brackets.
// A local part that the parser would not read back unquoted, like one with
// a leading apostrophe or letters it doesn't accept unquoted, is quoted too.
func addrSpec(addr *mail.Address) string {
	at := strings.LastIndexByte(addr.Address, '@')
	if at < 0 {
		// Not an address that mail.Address.String could format,
		// it would append an @ to a hand-built value without domain
		return addr.Address
	}
	s := (&mail.Address{Address: addr.Address}).String()
	s = strings.TrimSuffix(strings.TrimPrefix(s, "<"), ">")
	if strings.HasPrefix(s, `"`) || isUnquotedLocalPart(addr.Address[:at]) {
		return s
	}
	return quoteString(addr.Address[:at]) + addr.Address[at:]
}

// encodedName returns name as RFC 2047 B encoded-words of at most the 75
// characters that RFC 2047 allows, split at rune boundaries. A word that
// would hold only ASCII text, like the ")" or "@" of a long name with an
// address in parentheses, is not written, because Python's email package
// writes such text unencoded and unquoted when it writes the header, so
// that the ";" of "(Vorstand; Finanzen)" ends the address list, and
// ParseAddress refuses an @ or =? in it, see readEncodedWords: then the
// name is one longer word, which holds its other runes too.
func encodedName(name string) string {
	const (
		prefix, suffix = "=?utf-8?b?", "?="
		// The most bytes whose base64 text fits into a word
		maxBytes = (75 - len(prefix) - len(suffix)) / 4 * 3
	)
	var words []string
	for rest := name; rest != ""; {
		n := min(len(rest), maxBytes)
		for n < len(rest) && !utf8.RuneStart(rest[n]) {
			n--
		}
		text := rest[:n]
		if isASCII(text) {
			return prefix + base64.StdEncoding.EncodeToString([]byte(name)) + suffix
		}
		words = append(words, prefix+base64.StdEncoding.EncodeToString([]byte(text))+suffix)
		rest = rest[n:]
	}
	return strings.Join(words, " ")
}

// asciiAddress formats addr like AddressFrom, but RFC 2047 encodes
// a non-ASCII name like mail.Address.String does.
func asciiAddress(addr *mail.Address) string {
	name := cleanName(addr.Name)
	switch {
	case name == "":
		return addrSpecAlone(addr)
	case !isASCII(name) && strings.ContainsAny(name, "\"#$%&'(),.:;<>@[]^`{|}~\\"):
		// Like mail.Address.String, because an encoded-word
		// in a name must not hold these characters unencoded,
		// and also for a backslash, which RFC 2047 doesn't allow
		// in a Q encoded word in a name either: ParseAddress
		// removes it from an unquoted name before decoding
		name = encodedName(name)
	case !isASCII(name):
		name = mime.QEncoding.Encode("utf-8", name)
	default:
		name = quoteName(name)
	}
	return name + " <" + addrSpec(addr) + ">"
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// NormalizedAddress parses an email address using lenient validation
// that fixes common malformations and normalizes the address part to lowercase.
// This is more permissive than the standard net/mail.ParseAddress function.
func NormalizedAddress[S ~string](addr S) (normalized Address, err error) {
	return Address(addr).Normalized()
}

// Normalized parses the email address using lenient validation
// that fixes common malformations and normalizes the address part to lowercase.
// This is more permissive than the standard net/mail.ParseAddress function.
func (a Address) Normalized() (Address, error) {
	parsed, err := a.Parse()
	if err != nil {
		return a, err
	}
	return AddressFrom(parsed), nil
}

// Parse converts the Address to a *mail.Address using lenient validation
// that fixes common malformations and normalizes the address part to lowercase.
// This is more permissive than the standard net/mail.ParseAddress function.
func (a Address) Parse() (*mail.Address, error) {
	return ParseAddress(string(a))
}

// ASCII returns the normalized address, but with
// a non-ASCII name RFC 2047 encoded like mail.Address.String does,
// as required for message headers, or the unchanged address
// if it can't be normalized. The address part is not encoded,
// so an address part with non-ASCII characters stays non-ASCII.
func (a Address) ASCII() string {
	parsed, err := a.Parse()
	if err != nil {
		return string(a)
	}
	return asciiAddress(parsed)
}

// Scan implements the database/sql.Scanner interface.
// Surrounding whitespace is trimmed. SQL NULL and a blank string are "".
// An invalid address is kept after that trim, without an error.
func (a *Address) Scan(value any) error {
	return internal.ScanNormalized(a, value, internal.Trim[Address], nil)
}

// Value implements the database/sql/driver.Valuer interface.
// It returns the trimmed address, or SQL NULL for a blank one.
// An invalid address is written after that trim. When the trimmed text
// contains a control character (other than tab), a bidi embedding/override/
// isolate, or invalid UTF-8, it writes the normalized address—or strips
// those unsafe runes if the address cannot be normalized.
func (a Address) Value() (driver.Value, error) {
	text, err := writableAddress(a)
	if err != nil || text == "" {
		return nil, err
	}
	return text, nil
}

// MarshalJSON implements encoding/json.Marshaler by writing the
// trimmed address, or "" for a blank Address.
func (a Address) MarshalJSON() ([]byte, error) {
	text, err := writableAddress(a)
	if err != nil {
		return nil, err
	}
	return json.Marshal(text)
}

// UnmarshalJSON implements encoding/json.Unmarshaler.
// A JSON string is stored like Scan stores it, JSON null leaves the
// Address unchanged like encoding/json does for a string type,
// and any other JSON value is an error.
func (a *Address) UnmarshalJSON(data []byte) error {
	return internal.UnmarshalJSONNormalized(a, data, false, internal.Trim[Address], nil)
}

// MarshalText implements encoding.TextMarshaler like MarshalJSON,
// so that encoding/xml and strfmt write the trimmed address.
// encoding/json writes map keys of string types as they are
// and doesn't call MarshalText for them.
func (a Address) MarshalText() ([]byte, error) {
	text, err := writableAddress(a)
	if err != nil {
		return nil, err
	}
	return []byte(text), nil
}

// MarshalXMLAttr implements encoding/xml.MarshalerAttr by writing the
// text of MarshalText, and no attribute for a nil pointer, because
// encoding/xml calls MarshalText through a nil pointer attribute field
// and panics.
func (a *Address) MarshalXMLAttr(name xml.Name) (xml.Attr, error) {
	return internal.MarshalXMLAttrText(a, name)
}

// UnmarshalXML implements encoding/xml.Unmarshaler
// by storing the text of the element like Scan stores it.
func (a *Address) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	return internal.UnmarshalXMLNormalized(a, d, start, internal.Trim[Address], nil)
}

// UnmarshalXMLAttr implements encoding/xml.UnmarshalerAttr
// by storing the attribute value like Scan stores it.
func (a *Address) UnmarshalXMLAttr(attr xml.Attr) error {
	return internal.UnmarshalXMLAttrNormalized(a, attr, internal.Trim[Address], nil)
}

// ScanString implements the strfmt.Scannable interface.
// Without validate it stores source like Scan, with validate it stores
// the normalized address or returns the error of Normalized,
// also for a blank source.
func (a *Address) ScanString(source string, validate bool) error {
	if !validate {
		// Like Scan, without building the error that it drops
		return internal.ScanStringNormalized(a, source, false, false, internal.Trim[Address], nil)
	}
	return internal.ScanStringNormalized(a, source, true, false, Address.Normalized, nil)
}

// Validate checks if the Address is a valid email address format.
// Returns an error if the address cannot be parsed.
func (a Address) Validate() error {
	_, err := a.Parse()
	return err
}

// writableAddress trims a. When the text has a control character (other than
// tab), a bidi embedding/override/isolate, or invalid UTF-8, it returns the
// normalized address—or strips those unsafe runes if Normalized returns an
// error. A blank address returns "", nil.
func writableAddress(a Address) (string, error) {
	text := strutil.TrimSpace(string(a))
	if text == "" {
		return "", nil
	}
	if !hasUnsafeRune(text) {
		return text, nil
	}
	norm, err := Address(text).Normalized()
	if err != nil {
		return stripUnsafeRunes(text), nil
	}
	return string(norm), nil
}

// Valid returns true if the Address is a valid email address format.
func (a Address) Valid() bool {
	return a.Validate() == nil
}

// ValidAndNormalized returns true if the Address is valid and already normalized.
func (a Address) ValidAndNormalized() bool {
	norm, err := a.Normalized()
	return err == nil && a == norm
}

// Nullable converts the Address to a NullableAddress type.
func (a Address) Nullable() NullableAddress {
	return NullableAddress(a)
}

// NamePart extracts the display name part from the email address.
// Returns an empty string if no name part is present.
func (a Address) NamePart() (string, error) {
	parsed, err := a.Parse()
	if err != nil {
		return "", err
	}
	return parsed.Name, nil
}

// AddressPartString returns the normalized lowercase address part
// (local-part@domain without the display name) from an email address.
// This strips any display name and returns just the email address.
// A local part that needs quotes is returned quoted,
// like "a b"@example.com.
func (a Address) AddressPartString() (string, error) {
	parsed, err := a.Parse()
	if err != nil {
		return "", err
	}
	return addrSpec(parsed), nil
}

// AddressPart returns the normalized lowercase address part
// (local-part@domain without the display name) as an Address type.
// This strips any display name and returns just the email address.
func (a Address) AddressPart() (Address, error) {
	addr, err := a.AddressPartString()
	return Address(addr), err
}

// LocalPart returns the part of the email address before the @ symbol.
// This is the local part of the email address (e.g., "user" from "user@example.com").
// A local part that needs quotes is returned quoted, like "a b".
func (a Address) LocalPart() (string, error) {
	addr, err := a.AddressPartString()
	if err != nil {
		return "", err
	}
	// The last @, because a quoted local part can contain one
	return addr[:strings.LastIndexByte(addr, '@')], nil
}

// DomainPart returns the domain part of the email address (after the @ symbol).
// This is a simple string extraction that doesn't require parsing.
// Returns an empty string if no @ symbol is found.
func (a Address) DomainPart() string {
	s := string(a)
	i := strings.LastIndexByte(s, '@')
	if i < 0 {
		return ""
	}
	return strings.TrimRight(s[i+1:], "> \t\r\n")
}

// AsList converts the Address to an AddressList containing this single address.
func (a Address) AsList() AddressList {
	return AddressList(a)
}

// JSONSchema returns the JSON schema definition for the Address type.
// This is used for API documentation and validation.
func (Address) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Title:  "Email Address",
		Type:   "string",
		Format: "email",
	}
}
