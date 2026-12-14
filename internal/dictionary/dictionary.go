// Package dictionary is the versioned vocabulary from "Rule schema and
// dictionary": which fields, operators, and enum values a validity rule may
// legally reference. It enforces one check — a rule is legal only if its
// field exists, its operator suits that field's type, and its value is
// valid for that field — before any rule reaches the live PNR evaluator.
package dictionary

import "strings"

// DataType is the type system for dictionary fields: enum, datetime,
// integer, string, or boolean. The type decides which operators are legal
// on the field.
type DataType string

const (
	TypeEnum     DataType = "enum"
	TypeDatetime DataType = "datetime"
	TypeInteger  DataType = "integer"
	TypeString   DataType = "string"
	TypeBoolean  DataType = "boolean"
)

// Field is one PNR attribute a rule may reference: its canonical path, its
// data type, and — for enum fields — its allowed value set.
type Field struct {
	Path          string
	Type          DataType
	AllowedValues []string // only meaningful when Type == TypeEnum
}

// Operator is one test, tagged with the data types it works on.
type Operator struct {
	Name      string
	AppliesTo []DataType
}

// Dictionary is the versioned vocabulary: fields plus operators. It's
// seeded narrow (only what today's rules reference) and grows rule by
// rule, never catalogued upfront — see "Three practical constraints".
//
// Vocabularies and Rules describe the authoring side: the legal values of
// each requirement field and the shape of each rule template. The AI
// authoring tool builds both its form and its LLM schema from them, so the
// model can only ever choose a value TDMS knows how to generate.
type Dictionary struct {
	Version      string
	Fields       map[string]Field
	Operators    map[string]Operator
	Vocabularies map[string]Vocabulary
	Rules        []RuleTemplate
}

// Vocabulary names for the requirement fields.
const (
	VocabTripType      = "trip_type"
	VocabCabin         = "cabin"
	VocabPassengerType = "passenger_type"
	VocabAirline       = "airline"
	VocabAirport       = "airport"
	VocabBookingStatus = "booking_status"
	VocabAncillary     = "ancillary"
)

// Term is one legal value of a vocabulary: the code written into the
// block, a human label, help text for QA and the LLM, and free-form
// attributes (e.g. a cabin's booking class).
type Term struct {
	Code  string
	Label string
	Help  string
	Attrs map[string]string
}

// Supported reports whether TDMS can generate test data for the term yet.
// Unsupported terms are listed so the form can show them, disabled.
func (t Term) Supported() bool { return t.Attrs["supported"] != "false" }

// Vocabulary is the ordered set of legal values for one requirement
// field. A non-strict vocabulary (airports) only suggests values; any
// value matching the field's grammar is accepted.
type Vocabulary struct {
	Name   string
	Label  string
	Help   string
	Strict bool
	Terms  []Term
}

// Term looks a code up, case-insensitively.
func (v Vocabulary) Term(code string) (Term, bool) {
	for _, t := range v.Terms {
		if strings.EqualFold(t.Code, code) {
			return t, true
		}
	}
	return Term{}, false
}

// Codes lists the vocabulary's codes in dictionary order.
func (v Vocabulary) Codes() []string {
	codes := make([]string, len(v.Terms))
	for i, t := range v.Terms {
		codes[i] = t.Code
	}
	return codes
}

// Vocab returns a vocabulary by name; an unknown name yields an empty one.
func (d *Dictionary) Vocab(name string) Vocabulary {
	return d.Vocabularies[name]
}

func (d *Dictionary) Field(path string) (Field, bool) {
	f, ok := d.Fields[path]
	return f, ok
}

func (d *Dictionary) Operator(name string) (Operator, bool) {
	o, ok := d.Operators[name]
	return o, ok
}

// OperatorAppliesTo reports whether operator opName is legal on data type t.
func (d *Dictionary) OperatorAppliesTo(opName string, t DataType) bool {
	op, ok := d.Operators[opName]
	if !ok {
		return false
	}
	for _, dt := range op.AppliesTo {
		if dt == t {
			return true
		}
	}
	return false
}
