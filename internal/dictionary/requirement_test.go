package dictionary

import (
	"strings"
	"testing"
	"time"

	"github.com/soumya-ranjan-000/tdms/internal/model"
)

func validRequirement() model.Requirement {
	return model.Requirement{
		Airline:     "EK",
		TripType:    "round_trip",
		Passengers:  map[string]int{"ADT": 1},
		Route:       "AUH-LHR",
		Depart:      "T+90d",
		Return:      "T+97d",
		Cabin:       "economy",
		Ticketed:    true,
		Ancillaries: map[string]string{"seat": "none"},
	}
}

func TestValidateRequirementAcceptsAValidRequirement(t *testing.T) {
	if errs := Seed().ValidateRequirement(validRequirement(), time.Now()); len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
}

func TestValidateRequirementRejects(t *testing.T) {
	cases := map[string]struct {
		mutate func(*model.Requirement)
		field  string
	}{
		"unknown airline":         {func(r *model.Requirement) { r.Airline = "ZZ" }, "requirement.airline"},
		"unknown trip type":       {func(r *model.Requirement) { r.TripType = "multi_city" }, "requirement.trip_type"},
		"bad route":               {func(r *model.Requirement) { r.Route = "AUHLHR" }, "requirement.route"},
		"same origin and dest":    {func(r *model.Requirement) { r.Route = "LHR-lhr" }, "requirement.route"},
		"unknown cabin":           {func(r *model.Requirement) { r.Cabin = "steerage" }, "requirement.cabin"},
		"no passengers":           {func(r *model.Requirement) { r.Passengers = map[string]int{"ADT": 0} }, "requirement.passengers"},
		"unknown passenger type":  {func(r *model.Requirement) { r.Passengers = map[string]int{"PET": 1} }, "requirement.passengers"},
		"too many passengers":     {func(r *model.Requirement) { r.Passengers = map[string]int{"ADT": 6, "CHD": 4} }, "requirement.passengers"},
		"no adult":                {func(r *model.Requirement) { r.Passengers = map[string]int{"CHD": 2} }, "requirement.passengers"},
		"more infants than adult": {func(r *model.Requirement) { r.Passengers = map[string]int{"ADT": 1, "INF": 2} }, "requirement.passengers"},
		"bad depart":              {func(r *model.Requirement) { r.Depart = "90d" }, "requirement.depart"},
		"round trip no return":    {func(r *model.Requirement) { r.Return = "" }, "requirement.return"},
		"return before depart":    {func(r *model.Requirement) { r.Return = "T+10d" }, "requirement.return"},
		"unsupported ancillary":   {func(r *model.Requirement) { r.Ancillaries["seat"] = "window" }, "requirement.ancillaries.seat"},
		"unknown ancillary":       {func(r *model.Requirement) { r.Ancillaries["meal"] = "none" }, "requirement.ancillaries.meal"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			req := validRequirement()
			c.mutate(&req)
			errs := Seed().ValidateRequirement(req, time.Now())
			if len(errs) != 1 || errs[0].Field != c.field {
				t.Fatalf("got %v, want exactly one error on %s", errs, c.field)
			}
		})
	}
}

func TestStudentsAndSeniorsCountAsAdults(t *testing.T) {
	req := validRequirement()
	req.Passengers = map[string]int{"SEN": 1, "INF": 1}
	if errs := Seed().ValidateRequirement(req, time.Now()); len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
}

func TestBookingStatusFieldMatchesItsVocabulary(t *testing.T) {
	d := Seed()
	field, _ := d.Field("booking.status")
	if strings.Join(field.AllowedValues, ",") != strings.Join(d.Vocab(VocabBookingStatus).Codes(), ",") {
		t.Fatalf("booking.status allowed values drifted from the vocabulary")
	}
}

func TestEveryRuleTemplateCompiles(t *testing.T) {
	d := Seed()
	examples := map[string]map[string]any{
		RuleBookingStatus: {"valid_when": []any{"CONFIRMED"}, "consumed_when": "CANCELLED"},
		RuleCheckinWindow: {"opens_hrs": 48, "closes_hrs": 2},
	}
	for _, tmpl := range d.Rules {
		params, ok := examples[tmpl.Name]
		if !ok {
			t.Fatalf("rule template %s has no example here", tmpl.Name)
		}
		if _, err := d.Compile(model.Rule{Name: tmpl.Name, Params: params}); err != nil {
			t.Fatalf("%s: %v", tmpl.Name, err)
		}
	}
}
