package authoring

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/soumya-ranjan-000/tdms/internal/dictionary"
	"github.com/soumya-ranjan-000/tdms/internal/ingest"
	"github.com/soumya-ranjan-000/tdms/internal/llm"
	"github.com/soumya-ranjan-000/tdms/internal/qmetry"
)

var now = time.Date(2026, 9, 28, 10, 0, 0, 0, time.UTC)

// designDocForm is the design doc's worked example, plus the return date a
// round trip needs.
func designDocForm() Form {
	return Form{
		Airline: "EK", TripType: "round_trip", Origin: "AUH", Destination: "LHR",
		Passengers: map[string]int{"ADT": 1},
		Depart:     RelDate{90, "d"}, Return: RelDate{97, "d"},
		Cabin: "economy", Ticketed: true, Class: "OWNED",
		StatusRule: true, ValidWhen: []string{"TICKETED", "CONFIRMED"}, ConsumedWhen: "REFUNDED",
		CheckinRule: true, OpensHrs: 48, ClosesHrs: 2,
		Ancillaries: map[string]string{"seat": "none", "baggage": "none", "lounge": "none"},
	}
}

const designDocYAML = `requirement:
  airline: EK
  trip_type: round_trip
  passengers:
    ADT: 1
  route: AUH-LHR
  depart: T+90d
  return: T+97d
  cabin: economy
  ticketed: true
  ancillaries:
    baggage: none
    lounge: none
    seat: none
validity:
  class: OWNED
  rules:
    - booking_status: {valid_when: [CONFIRMED, TICKETED], consumed_when: REFUNDED}
    - checkin_window: {opens_hrs: 48, closes_hrs: 2}
`

func TestGenerateRendersTheCanonicalBlock(t *testing.T) {
	dict := dictionary.Seed()
	res, err := Generate(dict, designDocForm(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Errors) > 0 {
		t.Fatalf("unexpected errors: %v", res.Errors)
	}
	if res.YAML != designDocYAML {
		t.Fatalf("YAML mismatch:\n%s\nwant:\n%s", res.YAML, designDocYAML)
	}
	if !strings.Contains(res.ReadBack, "Emirates booking for 1 adult, round trip AUH→LHR in economy") {
		t.Fatalf("unexpected read-back: %s", res.ReadBack)
	}
}

func TestGeneratedYAMLIsReadByIngestAndIsIdempotent(t *testing.T) {
	dict := dictionary.Seed()
	first, err := Generate(dict, designDocForm(), now)
	if err != nil {
		t.Fatal(err)
	}
	// Read it back the way a scan does, wrapped in QMetry's code macro.
	block, err := qmetry.ParseBlock("{code:java}" + first.YAML + "{code}")
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range block.Validity.Rules {
		if _, err := dict.Compile(rule); err != nil {
			t.Fatal(err)
		}
	}
	form, err := FormFromBlock(dict, *block)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Generate(dict, form, now)
	if err != nil {
		t.Fatal(err)
	}
	if again.YAML != first.YAML {
		t.Fatalf("regenerating from the generated block changed it:\n%s\nvs\n%s", again.YAML, first.YAML)
	}
}

// TestEditingAnExistingBlockKeepsItsHash: loading a block into the form and
// generating it again must not change its hash, or pasting it back would
// regenerate the test case's PNRs for nothing.
func TestEditingAnExistingBlockKeepsItsHash(t *testing.T) {
	dict := dictionary.Seed()
	for _, raw := range []string{
		`requirement:
  airline: EK
  trip_type: one_way
  passengers: {ADT: 1}
  route: DXB-LHR
  depart: T+30d
  cabin: economy
  ticketed: false
validity:
  class: SHARED
  rules:
    - booking_status: { valid_when: [CONFIRMED] }`,
		designDocYAML,
	} {
		current, err := qmetry.ParseBlock(raw)
		if err != nil {
			t.Fatal(err)
		}
		form, err := FormFromBlock(dict, *current)
		if err != nil {
			t.Fatal(err)
		}
		res, err := Generate(dict, form, now)
		if err != nil || len(res.Errors) > 0 {
			t.Fatal(err, res.Errors)
		}
		before, _ := ingest.Hash(current)
		after, _ := ingest.Hash(&res.Block)
		if before != after {
			t.Fatalf("hash changed for an unedited block:\n%s\nbecame\n%s", raw, res.YAML)
		}
	}
}

func TestOneWayOmitsReturn(t *testing.T) {
	f := designDocForm()
	f.TripType = "one_way"
	res, err := Generate(dictionary.Seed(), f, now)
	if err != nil || len(res.Errors) > 0 {
		t.Fatal(err, res.Errors)
	}
	if strings.Contains(res.YAML, "return:") {
		t.Fatalf("one-way block has a return date:\n%s", res.YAML)
	}
}

func TestValidateCatchesUnusableBlocks(t *testing.T) {
	cases := map[string]struct {
		mutate func(*Form)
		field  string
	}{
		"PNR dead on arrival": {func(f *Form) { f.ValidWhen = []string{"CONFIRMED"} }, FieldBookingStatus},
		"consumed is valid":   {func(f *Form) { f.ConsumedWhen = "TICKETED" }, FieldBookingStatus},
		"no valid statuses":   {func(f *Form) { f.ValidWhen = nil }, FieldBookingStatus},
		"window closes first": {func(f *Form) { f.OpensHrs, f.ClosesHrs = 2, 48 }, FieldCheckinWindow},
		"missing airport":     {func(f *Form) { f.Destination = "" }, "requirement.route"},
		"missing airline":     {func(f *Form) { f.Airline = "" }, "requirement.airline"},
		"no class":            {func(f *Form) { f.Class = "" }, FieldClass},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := designDocForm()
			c.mutate(&f)
			res, err := Generate(dictionary.Seed(), f, now)
			if err != nil {
				t.Fatal(err)
			}
			if res.YAML != "" {
				t.Fatal("YAML was produced for an invalid form")
			}
			found := false
			for _, e := range res.Errors {
				found = found || e.Field == c.field
			}
			if !found {
				t.Fatalf("errors %v don't include %s", res.Errors, c.field)
			}
		})
	}
}

func TestWarningsFlagMisdeclaration(t *testing.T) {
	f := designDocForm()
	f.Class = "SHARED"
	f.ConsumedWhen = "CANCELLED"
	res, _ := Generate(dictionary.Seed(), f, now)
	joined := strings.Join(res.Warnings, "\n")
	if !strings.Contains(joined, "Did you mean OWNED?") || !strings.Contains(joined, "REFUNDED") {
		t.Fatalf("missing warnings: %v", res.Warnings)
	}
}

func TestSchemaOnlyUsesDictionaryValues(t *testing.T) {
	dict := dictionary.Seed()
	allowed := map[string]bool{NotStated: true, noConsumedStatus: true, "yes": true, "no": true,
		"OWNED": true, "SHARED": true, "days": true, "weeks": true}
	for _, v := range dict.Vocabularies {
		for _, c := range v.Codes() {
			allowed[c] = true
		}
	}
	var walk func(any)
	walk = func(n any) {
		switch v := n.(type) {
		case map[string]any:
			if enum, ok := v["enum"].([]string); ok {
				for _, e := range enum {
					if !allowed[e] {
						t.Errorf("schema enum value %q isn't from the dictionary", e)
					}
				}
			}
			if _, ok := v["oneOf"]; ok {
				t.Error("schema uses oneOf, which not every provider supports")
			}
			if v["type"] == "object" && v["additionalProperties"] != false {
				t.Error("object schema allows additional properties")
			}
			for _, child := range v {
				walk(child)
			}
		}
	}
	walk(Schema(dict))
	if _, err := json.Marshal(Schema(dict)); err != nil {
		t.Fatal(err)
	}
}

var chatbotCase = Source{
	Key:          "ACP-TC-9",
	Summary:      "Chatbot cancels a ticketed booking from Abu Dhabi to LHR",
	Description:  "The passenger asks the chatbot to cancel their trip.",
	Precondition: "A ticketed booking exists for 2 adults and 1 child, departing in 3 weeks, business class, on Emirates.",
	Steps: []Step{{
		Action:   "Ask the chatbot to cancel the booking.",
		Expected: "The booking is cancelled and refunded.",
	}},
}

func answer(t *testing.T, mutate func(map[string]any)) string {
	t.Helper()
	a := map[string]any{
		"airline":     map[string]any{"value": "EK", "evidence": "on Emirates"},
		"trip_type":   map[string]any{"value": "NOT_STATED", "evidence": ""},
		"origin":      map[string]any{"value": "AUH", "evidence": "from Abu Dhabi"},
		"destination": map[string]any{"value": "LHR", "evidence": "to LHR"},
		"passengers": []any{
			map[string]any{"type": "ADT", "count": 2, "evidence": "2 adults"},
			map[string]any{"type": "CHD", "count": 1, "evidence": "1 child"},
		},
		"depart":   map[string]any{"amount": 3, "unit": "weeks", "evidence": "departing in 3 weeks"},
		"return":   map[string]any{"amount": 0, "unit": "days", "evidence": ""},
		"cabin":    map[string]any{"value": "business", "evidence": "business class"},
		"ticketed": map[string]any{"value": "yes", "evidence": "A ticketed booking exists"},
		"class":    map[string]any{"value": "OWNED", "evidence": "cancel the booking"},
		"booking_status": map[string]any{"applies": true, "valid_when": []any{"TICKETED"},
			"consumed_when": "REFUNDED", "evidence": "The booking is cancelled and refunded"},
		"checkin_window":     map[string]any{"applies": false, "opens_hrs": 0, "closes_hrs": 0, "evidence": ""},
		"ancillaries_needed": []any{},
		"notes":              []any{},
	}
	if mutate != nil {
		mutate(a)
	}
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestExtractFillsTheFormFromVerifiedQuotes(t *testing.T) {
	dict := dictionary.Seed()
	fake := &llm.Fake{Answer: answer(t, nil)}
	d, err := Extract(context.Background(), fake, dict, chatbotCase)
	if err != nil {
		t.Fatal(err)
	}
	f := d.Form
	if f.Airline != "EK" || f.Origin != "AUH" || f.Destination != "LHR" || f.Cabin != "business" ||
		!f.Ticketed || f.Class != "OWNED" || f.Depart != (RelDate{3, "w"}) ||
		f.Passengers["ADT"] != 2 || f.Passengers["CHD"] != 1 || f.ConsumedWhen != "REFUNDED" {
		t.Fatalf("unexpected form: %+v", f)
	}
	if got := d.Provenance[KeyRoute].Kind; got != ProvExtracted {
		t.Fatalf("route provenance = %s, want extracted (Abu Dhabi names AUH)", got)
	}
	if got := d.Provenance[KeyTripType].Kind; got != ProvDefault {
		t.Fatalf("trip type provenance = %s, want default", got)
	}
	if !strings.Contains(fake.Last.Prompt, "departing in 3 weeks") {
		t.Fatal("the test case text wasn't sent to the model")
	}
	res, err := Generate(dict, f, now)
	if err != nil || len(res.Errors) > 0 {
		t.Fatalf("the extracted form doesn't generate: %v %v", err, res.Errors)
	}
}

func TestExtractDropsValuesWithFabricatedQuotes(t *testing.T) {
	dict := dictionary.Seed()
	fake := &llm.Fake{Answer: answer(t, func(a map[string]any) {
		a["cabin"] = map[string]any{"value": "first", "evidence": "in first class"}
		a["destination"] = map[string]any{"value": "JFK", "evidence": "to New York"}
		a["passengers"] = []any{map[string]any{"type": "ADT", "count": 4, "evidence": "four adults"}}
	})}
	d, err := Extract(context.Background(), fake, dict, chatbotCase)
	if err != nil {
		t.Fatal(err)
	}
	if d.Form.Cabin != "economy" || d.Provenance[KeyCabin].Kind != ProvDefault ||
		!strings.Contains(d.Provenance[KeyCabin].Note, "isn't in the test case") {
		t.Fatalf("fabricated cabin was used: %+v %+v", d.Form.Cabin, d.Provenance[KeyCabin])
	}
	if d.Form.Destination != "" || d.Provenance[KeyRoute].Kind != ProvMissing {
		t.Fatalf("fabricated route was used: %+v", d.Provenance[KeyRoute])
	}
	if d.Form.Passengers["ADT"] != 1 || d.Provenance[KeyPassengers].Kind != ProvDefault {
		t.Fatalf("fabricated passengers were used: %v", d.Form.Passengers)
	}
}

func TestExtractMarksInterpretedValuesAsInferred(t *testing.T) {
	src := chatbotCase
	src.Precondition = "A ticketed booking exists for 2 adults and 1 child, departing next month, business class, on Emirates."
	fake := &llm.Fake{Answer: answer(t, func(a map[string]any) {
		a["depart"] = map[string]any{"amount": 30, "unit": "days", "evidence": "departing next month"}
	})}
	d, err := Extract(context.Background(), fake, dictionary.Seed(), src)
	if err != nil {
		t.Fatal(err)
	}
	if d.Form.Depart != (RelDate{30, "d"}) || d.Provenance[KeyDepart].Kind != ProvInferred {
		t.Fatalf("got %+v %+v, want 30d inferred", d.Form.Depart, d.Provenance[KeyDepart])
	}
}

func TestExtractRejectsAnswersOutsideTheSchema(t *testing.T) {
	fake := &llm.Fake{Answer: answer(t, func(a map[string]any) { a["seat"] = "12A" })}
	if _, err := Extract(context.Background(), fake, dictionary.Seed(), chatbotCase); err == nil {
		t.Fatal("an answer with an unknown field was accepted")
	}
}

func TestExtractIgnoresUnknownEnumValues(t *testing.T) {
	fake := &llm.Fake{Answer: answer(t, func(a map[string]any) {
		a["cabin"] = map[string]any{"value": "suite", "evidence": "business class"}
		a["booking_status"] = map[string]any{"applies": true, "valid_when": []any{"EXPLODED"},
			"consumed_when": "NONE", "evidence": "A ticketed booking exists"}
	})}
	d, err := Extract(context.Background(), fake, dictionary.Seed(), chatbotCase)
	if err != nil {
		t.Fatal(err)
	}
	if d.Form.Cabin != "economy" || d.Form.ValidWhen[0] != "TICKETED" {
		t.Fatalf("unknown enum values leaked into the form: %+v", d.Form)
	}
}

func TestExtractWarnsAboutAncillaries(t *testing.T) {
	src := chatbotCase
	src.Precondition += " The passenger has a window seat selected."
	fake := &llm.Fake{Answer: answer(t, func(a map[string]any) {
		a["ancillaries_needed"] = []any{map[string]any{"name": "seat", "evidence": "has a window seat selected"}}
	})}
	d, err := Extract(context.Background(), fake, dictionary.Seed(), src)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Warnings) != 1 || !strings.Contains(d.Warnings[0], "seat selection") {
		t.Fatalf("warnings = %v", d.Warnings)
	}
}

func TestNormalizeToleratesPunctuationButNotWords(t *testing.T) {
	src := normalize("Precondition: A “confirmed” booking—exists.\nStep 1: go")
	if !strings.Contains(src, normalize(`a "confirmed" booking - exists`)) {
		t.Fatal("punctuation differences broke a real quote")
	}
	if strings.Contains(src, normalize("a cancelled booking exists")) {
		t.Fatal("a changed word still matched")
	}
}
