package authoring

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/soumya-ranjan-000/tdms/internal/dictionary"
	"github.com/soumya-ranjan-000/tdms/internal/model"
)

// Form field keys used for inline errors, beyond ValidateRequirement's
// "requirement.<field>" keys.
const (
	FieldClass         = "validity.class"
	FieldBookingStatus = "validity.booking_status"
	FieldCheckinWindow = "validity.checkin_window"
)

// Result is what Generate hands the UI: either Errors to show inline, or
// the YAML with its plain-English read-back and any warnings.
type Result struct {
	Block    model.Block
	YAML     string
	ReadBack string
	Warnings []string
	Errors   []dictionary.FieldError
}

// Generate validates the form, then renders and self-checks its block.
func Generate(dict *dictionary.Dictionary, f Form, now time.Time) (Result, error) {
	block := f.Block(dict)
	res := Result{Block: block}
	if res.Errors = Validate(dict, f, block, now); len(res.Errors) > 0 {
		return res, nil
	}
	yamlText, err := RenderYAML(dict, block)
	if err != nil {
		return res, err
	}
	if err := SelfCheck(dict, yamlText, block); err != nil {
		return res, err
	}
	res.YAML = yamlText
	res.ReadBack = ReadBack(dict, block)
	res.Warnings = Warnings(block)
	return res, nil
}

// Validate runs every check a block must pass: the requirement against the
// dictionary and PSS, each rule through Compile, and the authoring-time
// checks that catch a block which would be legal but never usable.
func Validate(dict *dictionary.Dictionary, f Form, b model.Block, now time.Time) []dictionary.FieldError {
	var errs []dictionary.FieldError
	add := func(field, format string, args ...any) {
		errs = append(errs, dictionary.FieldError{Field: field, Message: fmt.Sprintf(format, args...)})
	}

	if f.Airline == "" {
		add("requirement.airline", "choose an airline")
	}
	req := b.Requirement
	if f.Origin == "" || f.Destination == "" {
		add("requirement.route", "enter both origin and destination")
		req.Route = "XXX-YYY" // still check everything else
	}
	errs = append(errs, dict.ValidateRequirement(req, now)...)

	switch b.Validity.Class {
	case model.ClassOwned, model.ClassShared:
	default:
		add(FieldClass, "choose OWNED or SHARED")
	}

	for _, rule := range b.Validity.Rules {
		field := "validity." + rule.Name
		if _, err := dict.Compile(rule); err != nil {
			add(field, "%v", err)
			continue
		}
		switch rule.Name {
		case dictionary.RuleBookingStatus:
			valid := rule.Params["valid_when"].([]any)
			consumed := rule.Params["consumed_when"]
			if consumed != nil && slices.Contains(valid, consumed) {
				add(field, "%s can't be both a valid status and the consumed status", consumed)
			}
			// A freshly generated PNR is CONFIRMED, or TICKETED when the
			// requirement asks for ticketing. If valid_when excludes that
			// status, every PNR TDMS makes is dead on arrival and regenerates
			// forever.
			fresh := freshStatus(b.Requirement.Ticketed)
			if !slices.Contains(valid, any(fresh)) {
				add(field, "a newly generated PNR is %s, which isn't in 'valid while status is'; it would never be usable", fresh)
			}
		case dictionary.RuleCheckinWindow:
			opens, closes := f.OpensHrs, f.ClosesHrs
			switch {
			case opens < 0 || closes < 0:
				add(field, "hours can't be negative")
			case closes >= opens:
				add(field, "check-in must close (%dh) after it opens (%dh), i.e. fewer hours before departure", closes, opens)
			}
		}
	}
	return errs
}

// Warnings is the design doc's mis-declaration guard: legal blocks whose
// parts disagree about what the test does. They don't block Generate.
func Warnings(b model.Block) []string {
	var warns []string
	var consumed string
	hasStatus := false
	for _, rule := range b.Validity.Rules {
		if rule.Name == dictionary.RuleBookingStatus {
			hasStatus = true
			if c, ok := rule.Params["consumed_when"].(string); ok {
				consumed = c
			}
		}
	}
	if b.Validity.Class == model.ClassShared && consumed != "" {
		warns = append(warns, fmt.Sprintf("You marked this test SHARED (read-only), but its rule expects it to move the booking to %s, which is a change. Did you mean OWNED?", consumed))
	}
	if b.Requirement.Ticketed && consumed == "CANCELLED" {
		warns = append(warns, "Cancelling a ticketed booking ends in REFUNDED, not CANCELLED. Consider 'consumed when' REFUNDED.")
	}
	if !hasStatus {
		warns = append(warns, "No booking status rule: TDMS won't notice if the booking is cancelled or flown, and will keep handing it out.")
	}
	return warns
}

// ReadBack describes the block in plain English, so QA confirms the intent
// rather than reading YAML.
func ReadBack(dict *dictionary.Dictionary, b model.Block) string {
	r := b.Requirement
	var pax []string
	for _, t := range dict.Vocab(dictionary.VocabPassengerType).Terms {
		if n := r.Passengers[t.Code]; n > 0 {
			label := strings.ToLower(t.Label)
			if n > 1 {
				label += "s"
			}
			pax = append(pax, fmt.Sprintf("%d %s", n, label))
		}
	}
	trip := "one way"
	if r.TripType == "round_trip" {
		trip = "round trip"
	}
	origin, destination, _ := dictionary.SplitRoute(r.Route)
	cabin, _ := dict.Vocab(dictionary.VocabCabin).Term(r.Cabin)
	airline, _ := dict.Vocab(dictionary.VocabAirline).Term(r.Airline)

	var sb strings.Builder
	name := airlineName(airline, r.Airline)
	fmt.Fprintf(&sb, "This test needs %s %s booking for %s, %s %s→%s in %s, departing %s",
		article(name), name, joinAnd(pax), trip, origin, destination,
		strings.ToLower(cabin.Label), describeDate(r.Depart))
	if r.Return != "" {
		fmt.Fprintf(&sb, " and returning %s", describeDate(r.Return))
	}
	if r.Ticketed {
		sb.WriteString(", paid and ticketed")
	} else {
		sb.WriteString(", confirmed but not ticketed")
	}
	sb.WriteString(".")

	for _, rule := range b.Validity.Rules {
		switch rule.Name {
		case dictionary.RuleBookingStatus:
			var statuses []string
			for _, s := range rule.Params["valid_when"].([]any) {
				statuses = append(statuses, fmt.Sprint(s))
			}
			fmt.Fprintf(&sb, " It stays usable while the booking is %s", joinOr(statuses))
			if c, ok := rule.Params["consumed_when"].(string); ok {
				fmt.Fprintf(&sb, ", and is used up once the test moves it to %s", c)
			}
			sb.WriteString(".")
		case dictionary.RuleCheckinWindow:
			fmt.Fprintf(&sb, " It expires once departure is less than %v hours away (check-in closes).", rule.Params["closes_hrs"])
		}
	}
	if b.Validity.Class == model.ClassShared {
		sb.WriteString(" The test only reads the booking (SHARED).")
	} else {
		sb.WriteString(" The test gets its own booking (OWNED).")
	}
	return sb.String()
}

func airlineName(t dictionary.Term, code string) string {
	if t.Label != "" {
		return t.Label
	}
	return code
}

func article(word string) string {
	if word != "" && strings.ContainsRune("AEIOUaeiou", rune(word[0])) {
		return "an"
	}
	return "a"
}

func describeDate(expr string) string {
	d, ok := ParseRelDate(expr)
	if !ok {
		return expr
	}
	days := d.Days()
	if days == 1 {
		return "tomorrow"
	}
	return fmt.Sprintf("%d days from the day the PNR is made", days)
}

func joinAnd(items []string) string { return join(items, "and") }
func joinOr(items []string) string  { return join(items, "or") }

func join(items []string, word string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	default:
		return strings.Join(items[:len(items)-1], ", ") + " " + word + " " + items[len(items)-1]
	}
}

// freshStatus is the booking status of a PNR TDMS has just generated.
func freshStatus(ticketed bool) string {
	if ticketed {
		return "TICKETED"
	}
	return "CONFIRMED"
}
