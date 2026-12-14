// Package authoring is the AI authoring tool's engine: it turns a test
// case's text into an editable form (via an LLM whose answer code checks
// line by line), and turns the form into a canonical, validated TDMS block.
// Per the design doc, the LLM never writes the block: it only proposes
// values from the dictionary, each backed by a quote from the test case,
// and code does all formatting and validation.
package authoring

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/soumya-ranjan-000/tdms/internal/dictionary"
	"github.com/soumya-ranjan-000/tdms/internal/model"
)

// Form is the editable test-data requirement and rules, one field per form
// control. It's what the LLM's answer is mapped onto, what QA edits, and
// what Block() turns into a TDMS block.
type Form struct {
	Airline     string
	TripType    string
	Origin      string
	Destination string
	Passengers  map[string]int
	Depart      RelDate
	Return      RelDate
	Cabin       string
	Ticketed    bool
	Class       string

	StatusRule   bool
	ValidWhen    []string
	ConsumedWhen string

	CheckinRule bool
	OpensHrs    int
	ClosesHrs   int

	// Ancillaries are always none today, so they aren't editable. They're
	// carried as-is from an existing block (which may omit them) so editing
	// it doesn't change its hash and needlessly regenerate its PNRs.
	Ancillaries map[string]string
}

// RelDate is a relative date as the form edits it: an amount and a unit
// ("d" or "w"), rendered as T+<amount><unit>.
type RelDate struct {
	Amount int
	Unit   string
}

func (r RelDate) String() string {
	unit := r.Unit
	if unit != "w" {
		unit = "d"
	}
	return "T+" + strconv.Itoa(r.Amount) + unit
}

// Days is the offset in days.
func (r RelDate) Days() int {
	if r.Unit == "w" {
		return r.Amount * 7
	}
	return r.Amount
}

var relDatePattern = regexp.MustCompile(`^T\+(\d+)([dw]?)$`)

// ParseRelDate reads a T+<n>[d|w] expression.
func ParseRelDate(expr string) (RelDate, bool) {
	m := relDatePattern.FindStringSubmatch(strings.TrimSpace(expr))
	if m == nil {
		return RelDate{}, false
	}
	n, _ := strconv.Atoi(m[1])
	unit := m[2]
	if unit == "" {
		unit = "d"
	}
	return RelDate{Amount: n, Unit: unit}, true
}

// Defaults are what code fills in when the test case doesn't say. Each one
// is shown in the form with a "Default" badge so QA can see it wasn't read
// from the test case.
func Defaults(dict *dictionary.Dictionary) Form {
	return Form{
		Airline:    dict.Vocab(dictionary.VocabAirline).Terms[0].Code,
		TripType:   "one_way",
		Passengers: map[string]int{"ADT": 1},
		Depart:     RelDate{Amount: 30, Unit: "d"},
		Return:     RelDate{Amount: 37, Unit: "d"},
		Cabin:      "economy",
		Class:      string(model.ClassOwned),
		StatusRule: true,
		ValidWhen:  []string{"CONFIRMED"},
		OpensHrs:   48,
		ClosesHrs:  2,
		// New blocks declare every ancillary explicitly, as the design doc does.
		Ancillaries: noAncillaries(dict),
	}
}

func noAncillaries(dict *dictionary.Dictionary) map[string]string {
	m := map[string]string{}
	for _, t := range dict.Vocab(dictionary.VocabAncillary).Terms {
		m[t.Code] = dictionary.AncillaryNone
	}
	return m
}

// Route is the ORG-DST route.
func (f Form) Route() string {
	return strings.ToUpper(f.Origin) + "-" + strings.ToUpper(f.Destination)
}

// Block builds the TDMS block the form describes, in canonical form:
// upper-cased codes, zero passenger counts dropped, rules in dictionary
// order and statuses in dictionary order.
func (f Form) Block(dict *dictionary.Dictionary) model.Block {
	passengers := map[string]int{}
	for code, n := range f.Passengers {
		if n > 0 {
			passengers[strings.ToUpper(code)] = n
		}
	}
	var ancillaries map[string]string
	if len(f.Ancillaries) > 0 {
		ancillaries = map[string]string{}
		for name, v := range f.Ancillaries {
			ancillaries[strings.ToLower(name)] = strings.ToLower(v)
		}
	}
	req := model.Requirement{
		Airline:     strings.ToUpper(f.Airline),
		TripType:    f.TripType,
		Passengers:  passengers,
		Route:       f.Route(),
		Depart:      f.Depart.String(),
		Cabin:       f.Cabin,
		Ticketed:    f.Ticketed,
		Ancillaries: ancillaries,
	}
	if f.TripType == "round_trip" {
		req.Return = f.Return.String()
	}

	var rules []model.Rule
	for _, tmpl := range dict.Rules {
		switch tmpl.Name {
		case dictionary.RuleBookingStatus:
			if !f.StatusRule {
				continue
			}
			params := map[string]any{"valid_when": toAny(orderedStatuses(dict, f.ValidWhen))}
			if f.ConsumedWhen != "" {
				params["consumed_when"] = strings.ToUpper(f.ConsumedWhen)
			}
			rules = append(rules, model.Rule{Name: tmpl.Name, Params: params})
		case dictionary.RuleCheckinWindow:
			if !f.CheckinRule {
				continue
			}
			rules = append(rules, model.Rule{Name: tmpl.Name, Params: map[string]any{
				"opens_hrs": f.OpensHrs, "closes_hrs": f.ClosesHrs,
			}})
		}
	}
	return model.Block{
		Requirement: req,
		Validity:    model.Validity{Class: model.Class(strings.ToUpper(f.Class)), Rules: rules},
	}
}

// FormFromBlock loads an existing block into the form, so QA can edit a
// test case's current TDMS block. It fails on anything the form can't
// represent, rather than silently dropping it.
func FormFromBlock(dict *dictionary.Dictionary, b model.Block) (Form, error) {
	f := Defaults(dict)
	r := b.Requirement
	f.Airline = r.Airline
	f.TripType = r.TripType
	if f.TripType == "" {
		f.TripType = "one_way"
	}
	f.Passengers = map[string]int{}
	for code, n := range r.Passengers {
		f.Passengers[strings.ToUpper(code)] = n
	}
	origin, destination, err := dictionary.SplitRoute(r.Route)
	if err != nil {
		return Form{}, err
	}
	f.Origin, f.Destination = strings.ToUpper(origin), strings.ToUpper(destination)
	var ok bool
	if f.Depart, ok = ParseRelDate(r.Depart); !ok {
		return Form{}, fmt.Errorf("depart %q is not a T+<n>[d|w] date", r.Depart)
	}
	if r.Return != "" {
		if f.Return, ok = ParseRelDate(r.Return); !ok {
			return Form{}, fmt.Errorf("return %q is not a T+<n>[d|w] date", r.Return)
		}
	}
	f.Cabin = strings.ToLower(r.Cabin)
	f.Ticketed = r.Ticketed
	f.Ancillaries = r.Ancillaries
	f.Class = string(b.Validity.Class)
	f.StatusRule, f.CheckinRule = false, false
	for _, rule := range b.Validity.Rules {
		checks, err := dict.Compile(rule)
		if err != nil {
			return Form{}, err
		}
		switch rule.Name {
		case dictionary.RuleBookingStatus:
			f.StatusRule = true
			f.ValidWhen = nil
			for _, v := range checks[0].Value.([]any) {
				f.ValidWhen = append(f.ValidWhen, fmt.Sprint(v))
			}
			f.ConsumedWhen = checks[0].ConsumedWhen
		case dictionary.RuleCheckinWindow:
			f.CheckinRule = true
			hours := checks[0].Value.(map[string]int)
			f.OpensHrs, f.ClosesHrs = hours["opens_hrs"], hours["closes_hrs"]
		}
	}
	return f, nil
}

// orderedStatuses de-duplicates and upper-cases statuses and puts them in
// dictionary order, so the same choice always renders the same list.
func orderedStatuses(dict *dictionary.Dictionary, statuses []string) []string {
	rank := map[string]int{}
	for i, code := range dict.Vocab(dictionary.VocabBookingStatus).Codes() {
		rank[code] = i
	}
	seen := map[string]bool{}
	var out []string
	for _, s := range statuses {
		s = strings.ToUpper(s)
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri, iok := rank[out[i]]
		rj, jok := rank[out[j]]
		if iok != jok {
			return iok
		}
		return ri < rj
	})
	return out
}

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

// FieldValue is a canonical string for one form field (keyed as in
// Provenance), so the UI can tell when QA has changed a filled value.
func (f Form) FieldValue(key string) string {
	switch key {
	case KeyAirline:
		return strings.ToUpper(f.Airline)
	case KeyTripType:
		return f.TripType
	case KeyRoute:
		return f.Route()
	case KeyPassengers:
		var parts []string
		for _, code := range sortedKeys(f.Passengers) {
			if n := f.Passengers[code]; n > 0 {
				parts = append(parts, fmt.Sprintf("%s=%d", strings.ToUpper(code), n))
			}
		}
		return strings.Join(parts, ",")
	case KeyDepart:
		return f.Depart.String()
	case KeyReturn:
		return f.Return.String()
	case KeyCabin:
		return f.Cabin
	case KeyTicketed:
		return strconv.FormatBool(f.Ticketed)
	case KeyClass:
		return strings.ToUpper(f.Class)
	case KeyBookingStatus:
		if !f.StatusRule {
			return "off"
		}
		return strings.Join(f.ValidWhen, ",") + "|" + f.ConsumedWhen
	case KeyCheckinWindow:
		if !f.CheckinRule {
			return "off"
		}
		return fmt.Sprintf("%d|%d", f.OpensHrs, f.ClosesHrs)
	}
	return ""
}
