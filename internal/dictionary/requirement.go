package dictionary

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/soumya-ranjan-000/tdms/internal/model"
	"github.com/soumya-ranjan-000/tdms/internal/reldate"
)

// AncillaryNone is the only ancillary value TDMS can generate today.
const AncillaryNone = "none"

// MaxPassengers is PSS's cap on passengers per online booking.
const MaxPassengers = 9

var iataCode = regexp.MustCompile(`^[A-Za-z]{3}$`)

// FieldError is one problem with one requirement field, keyed by its YAML
// path (e.g. "requirement.route") so the authoring form can show it inline.
type FieldError struct {
	Field   string
	Message string
}

func (e FieldError) Error() string { return e.Field + ": " + e.Message }

// ValidateRequirement checks the Do's against the dictionary and against
// what PSS will accept, so a bad requirement fails at authoring and at
// generation with the same message instead of as a PSS error. An empty
// airline or trip type is allowed (generation ignores airline and treats
// no trip type as one way); a set one must be a known term.
func (d *Dictionary) ValidateRequirement(req model.Requirement, now time.Time) []FieldError {
	var errs []FieldError
	add := func(field, format string, args ...any) {
		errs = append(errs, FieldError{Field: "requirement." + field, Message: fmt.Sprintf(format, args...)})
	}

	if req.Airline != "" {
		if _, ok := d.Vocab(VocabAirline).Term(req.Airline); !ok {
			add("airline", "%q is not a known airline", req.Airline)
		}
	}
	if req.TripType != "" {
		if _, ok := d.Vocab(VocabTripType).Term(req.TripType); !ok {
			add("trip_type", "%q is not a known trip type (one of %s)", req.TripType, strings.Join(d.Vocab(VocabTripType).Codes(), ", "))
		}
	}

	if origin, destination, err := SplitRoute(req.Route); err != nil {
		add("route", "%v", err)
	} else if strings.EqualFold(origin, destination) {
		add("route", "origin and destination are both %s", strings.ToUpper(origin))
	}

	if _, ok := d.Vocab(VocabCabin).Term(req.Cabin); !ok {
		add("cabin", "%q is not a known cabin (one of %s)", req.Cabin, strings.Join(d.Vocab(VocabCabin).Codes(), ", "))
	}

	errs = append(errs, d.validatePassengers(req.Passengers)...)

	depart, departErr := reldate.Parse(req.Depart, now)
	if departErr != nil {
		add("depart", "%v", departErr)
	}
	if req.TripType == "round_trip" {
		if req.Return == "" {
			add("return", "a round trip needs a return date")
		} else if ret, err := reldate.Parse(req.Return, now); err != nil {
			add("return", "%v", err)
		} else if departErr == nil && ret.Before(depart) {
			add("return", "return (%s) is before departure (%s)", req.Return, req.Depart)
		}
	}

	for name, value := range req.Ancillaries {
		if _, ok := d.Vocab(VocabAncillary).Term(name); !ok {
			add("ancillaries."+name, "%q is not a known ancillary", name)
		} else if value != "" && !strings.EqualFold(value, AncillaryNone) {
			add("ancillaries."+name, "ancillary generation not implemented yet (requirement declares %s: %s)", name, value)
		}
	}
	return errs
}

func (d *Dictionary) validatePassengers(counts map[string]int) []FieldError {
	var errs []FieldError
	add := func(format string, args ...any) {
		errs = append(errs, FieldError{Field: "requirement.passengers", Message: fmt.Sprintf(format, args...)})
	}
	types := d.Vocab(VocabPassengerType)
	total, adults, infants := 0, 0, 0
	for code, n := range counts {
		term, ok := types.Term(code)
		if !ok {
			add("%q is not a known passenger type (one of %s)", code, strings.Join(types.Codes(), ", "))
			continue
		}
		if n < 0 {
			add("%s count is negative", code)
			continue
		}
		total += n
		if term.Attrs["adult"] == "true" {
			adults += n
		}
		if term.Code == "INF" {
			infants += n
		}
	}
	if len(errs) > 0 {
		return errs
	}
	switch {
	case total == 0:
		add("no passengers with count > 0")
	case total > MaxPassengers:
		add("%d passengers; a booking allows at most %d", total, MaxPassengers)
	case adults == 0:
		add("at least one adult, student or senior is required")
	case infants > adults:
		add("%d infants but only %d adults; each infant needs an adult", infants, adults)
	}
	return errs
}

// SplitRoute splits an ORG-DST route into its two IATA codes.
func SplitRoute(route string) (origin, destination string, err error) {
	parts := strings.Split(route, "-")
	if len(parts) != 2 || !iataCode.MatchString(parts[0]) || !iataCode.MatchString(parts[1]) {
		return "", "", fmt.Errorf("route %q doesn't match the ORG-DST grammar (e.g. AUH-LHR)", route)
	}
	return parts[0], parts[1], nil
}
