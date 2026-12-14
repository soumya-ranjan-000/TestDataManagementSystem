package web

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/soumya-ranjan-000/tdms/internal/authoring"
	"github.com/soumya-ranjan-000/tdms/internal/dictionary"
	"github.com/soumya-ranjan-000/tdms/internal/model"
	"github.com/soumya-ranjan-000/tdms/internal/reldate"
)

// The reference page: everything a TDMS block may legally say, and what
// makes a PNR stop being usable once it exists.
//
// Every value on it is read out of the live dictionary and the example
// block is produced by the authoring tool's own Generate, so the page
// can't drift from what the Author form offers and what a scan enforces.
// Prose here only explains meaning; the codes, limits and rule parameters
// all come from code.

type dictionaryData struct {
	Version string
	Today   time.Time

	Example  string // a canonical block, rendered by authoring.Generate
	ReadBack string // that block in plain English
	Problem  string // set only if the example itself failed to build

	Req     []refField
	Vocabs  []dictionary.Vocabulary
	Dates   []refDate
	Classes []refChoice
	Rules   []dictionary.RuleTemplate
	Reasons []refReason

	Fields []dictionary.Field
	Ops    []dictionary.Operator
}

// refField is one key of the requirement: what it means, which vocabulary
// its value comes from, and the limits ValidateRequirement enforces.
type refField struct {
	Key      string
	Required string // "Required", "Optional", or when it becomes required
	Meaning  string
	Example  string
	Vocab    string // vocabulary name, for a link to its term table
	Limits   []string
}

// refDate is one relative-date expression, resolved against today so the
// grammar is concrete rather than abstract.
type refDate struct {
	Expr, Means, Resolves string
}

type refChoice struct {
	Code, Meaning string
}

// refReason is one way an instance leaves its slot, and what causes it.
type refReason struct {
	Code, Meaning, Cause string
}

func (s *Server) dictionaryPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "dictionary",
		page{Title: "Dictionary & rules", Active: "dictionary", Data: dictionaryReference(authorDict, time.Now())})
}

// dictionaryReference builds the whole page from the dictionary. It takes
// now so the relative-date examples (and the test) are deterministic.
func dictionaryReference(d *dictionary.Dictionary, now time.Time) dictionaryData {
	data := dictionaryData{
		Version: d.Version,
		Today:   now,
		Rules:   d.Rules,
		Classes: []refChoice{
			{Code: string(model.ClassOwned), Meaning: "The test changes the booking — cancels it, modifies it, checks in. It gets a PNR of its own."},
			{Code: string(model.ClassShared), Meaning: "The test only reads or retrieves the booking. TDMS records this and warns when the rules disagree with it; it does not yet hand one PNR to several test cases."},
		},
		Reasons: []refReason{
			{Code: string(model.ReasonConsumed), Meaning: "The test used the PNR up.",
				Cause: "The booking reached the status the block declares as consumed_when."},
			{Code: string(model.ReasonExpired), Meaning: "A time rule lapsed.",
				Cause: "Departure came close enough that the check-in window closed."},
			{Code: string(model.ReasonDead), Meaning: "The booking went bad on its own.",
				Cause: "The PNR is gone from PSS, or its status left valid_when without being the declared consumed_when."},
			{Code: string(model.ReasonManual), Meaning: "Someone asked for a fresh PNR.",
				Cause: "A Regenerate action from the Test cases page."},
			{Code: string(model.ReasonRequirementChanged), Meaning: "The block was edited.",
				Cause: "The block's hash changed, so the live PNR no longer matches what the test case asks for."},
			{Code: string(model.ReasonGenerationFailed), Meaning: "The PNR was booked but never finished.",
				Cause: "A later generation step (payment, ticketing) failed."},
		},
	}

	for _, name := range []string{dictionary.VocabAirline, dictionary.VocabTripType, dictionary.VocabAirport,
		dictionary.VocabPassengerType, dictionary.VocabCabin, dictionary.VocabBookingStatus, dictionary.VocabAncillary} {
		data.Vocabs = append(data.Vocabs, d.Vocab(name))
	}

	for _, f := range d.Fields {
		data.Fields = append(data.Fields, f)
	}
	sort.Slice(data.Fields, func(i, j int) bool { return data.Fields[i].Path < data.Fields[j].Path })
	for _, o := range d.Operators {
		data.Ops = append(data.Ops, o)
	}
	sort.Slice(data.Ops, func(i, j int) bool { return data.Ops[i].Name < data.Ops[j].Name })

	for _, ex := range []struct{ expr, means string }{
		{"T+1", "tomorrow — no unit means days"},
		{"T+30d", "30 days out"},
		{"T+12w", "12 weeks out"},
	} {
		date := refDate{Expr: ex.expr, Means: ex.means, Resolves: "—"}
		if t, err := reldate.Parse(ex.expr, now); err == nil {
			date.Resolves = t.Format("Mon, 2 Jan 2006")
		}
		data.Dates = append(data.Dates, date)
	}

	res, err := authoring.Generate(d, exampleForm(d), now)
	switch {
	case err != nil:
		data.Problem = "The example block couldn't be rendered: " + err.Error()
	case len(res.Errors) > 0:
		data.Problem = "The example block is no longer valid: " + res.Errors[0].Error()
	default:
		data.Example, data.ReadBack = res.YAML, res.ReadBack
	}
	data.Req = requirementReference(d, res.Block.Requirement)
	return data
}

// exampleForm is the design doc's worked example: a ticketed round trip
// whose test cancels it, with both rule templates in play.
func exampleForm(d *dictionary.Dictionary) authoring.Form {
	f := authoring.Defaults(d)
	f.TripType = "round_trip"
	f.Origin, f.Destination = "AUH", "LHR"
	f.Depart = authoring.RelDate{Amount: 90, Unit: "d"}
	f.Return = authoring.RelDate{Amount: 97, Unit: "d"}
	f.Ticketed = true
	f.ValidWhen = []string{"CONFIRMED", "TICKETED"}
	f.ConsumedWhen = "REFUNDED"
	f.CheckinRule = true
	return f
}

func requirementReference(d *dictionary.Dictionary, ex model.Requirement) []refField {
	paxTypes := d.Vocab(dictionary.VocabPassengerType)
	return []refField{
		{Key: "airline", Required: "Required by the form", Vocab: dictionary.VocabAirline, Example: ex.Airline,
			Meaning: "Which carrier to book with. The Author form insists on one; generation itself ignores it today.",
			Limits:  []string{"Must be one of the airline codes below."}},
		{Key: "trip_type", Required: "Required", Vocab: dictionary.VocabTripType, Example: ex.TripType,
			Meaning: "One way, or out and back on a single booking.",
			Limits:  []string{"A round trip must also carry a return date."}},
		{Key: "route", Required: "Required", Vocab: dictionary.VocabAirport, Example: ex.Route,
			Meaning: "Origin and destination, written ORG-DST.",
			Limits: []string{"Two 3-letter IATA codes joined by a hyphen.",
				"Origin and destination must differ.",
				"Any code matching the grammar is accepted — the list below is only suggestions."}},
		{Key: "passengers", Required: "Required", Vocab: dictionary.VocabPassengerType, Example: formatPassengers(ex.Passengers),
			Meaning: "How many of each passenger type travel. Types with no passengers are left out.",
			Limits: []string{
				fmt.Sprintf("At most %d passengers in total.", dictionary.MaxPassengers),
				"At least one " + strings.Join(adultCodes(paxTypes), ", ") + " — someone who counts as an adult.",
				"No more infants than adults: each INF travels on an adult's lap.",
				"No negative counts, and not everyone at zero."}},
		{Key: "depart", Required: "Required", Example: ex.Depart,
			Meaning: "When the outbound flight leaves, as a relative date.",
			Limits:  []string{"Must match the T+<n>[d|w] grammar."}},
		{Key: "return", Required: "Required for a round trip, omitted otherwise", Example: ex.Return,
			Meaning: "When the return flight leaves, as a relative date.",
			Limits:  []string{"Must match the T+<n>[d|w] grammar.", "Must not fall before the departure date."}},
		{Key: "cabin", Required: "Required", Vocab: dictionary.VocabCabin, Example: ex.Cabin,
			Meaning: "Which cabin to book. Each cabin maps to the booking class shown below.",
			Limits:  []string{"Must be one of the four cabins."}},
		{Key: "ticketed", Required: "Required", Example: fmt.Sprintf("%t", ex.Ticketed),
			Meaning: "true: TDMS pays and issues tickets, so a fresh PNR is TICKETED. false: it stops at CONFIRMED, unpaid.",
			Limits:  []string{"Whichever you choose, the fresh status it produces must be inside the booking status rule's valid_when."}},
		{Key: "ancillaries", Required: "Optional", Vocab: dictionary.VocabAncillary, Example: formatAncillaries(ex.Ancillaries),
			Meaning: "Extras on the booking. Listed explicitly in new blocks so a block says what it does and doesn't want.",
			Limits:  []string{"Every value must be " + dictionary.AncillaryNone + ": TDMS can't generate ancillaries yet."}},
	}
}

// adultCodes lists the passenger types that satisfy "at least one adult",
// read off the vocabulary rather than hard-coded here.
func adultCodes(v dictionary.Vocabulary) []string {
	var codes []string
	for _, t := range v.Terms {
		if t.Attrs["adult"] == "true" {
			codes = append(codes, t.Code)
		}
	}
	return codes
}

func formatPassengers(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s: %d", k, m[k])
	}
	return strings.Join(parts, ", ")
}

func formatAncillaries(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + ": " + m[k]
	}
	return strings.Join(parts, ", ")
}
