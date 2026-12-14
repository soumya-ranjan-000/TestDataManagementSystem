// Package generate is the "EmptySlot -> Generating -> Valid" step: it turns
// a requirement's Do's into a live PNR against the real target system
// (currently PSS at https://rag-chatbot-project-1.onrender.com, per the
// design doc's "Generation" gap).
package generate

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/soumya-ranjan-000/tdms/internal/dictionary"
	"github.com/soumya-ranjan-000/tdms/internal/model"
	"github.com/soumya-ranjan-000/tdms/internal/pss"
	"github.com/soumya-ranjan-000/tdms/internal/reldate"
)

var dict = dictionary.Seed()

type Generator struct {
	PSS *pss.Client
	// Logf, if set, receives one line per generation step for the run log.
	Logf func(format string, args ...any)
}

func (g *Generator) logf(format string, args ...any) {
	if g.Logf != nil {
		g.Logf(format, args...)
	}
}

func New(pssClient *pss.Client) *Generator {
	return &Generator{PSS: pssClient}
}

// Generate materializes a live PNR matching req and returns its test data:
// the record locator and the lead passenger's last name, which a test needs
// to retrieve the booking. testCaseKey seeds deterministic, collision-free
// synthetic passenger identities so repeated regenerations of the same slot
// reuse the same PSS passenger profiles instead of accumulating new ones.
//
// onBooked, if non-nil, runs the moment PSS has created the booking — before
// payment and ticketing — so the caller can record it while a later step can
// still fail. Once a booking exists, the returned PNR is non-empty even when
// err is not nil.
func (g *Generator) Generate(ctx context.Context, req model.Requirement, testCaseKey string, onBooked func(model.TestDatum) error) (model.TestDatum, error) {
	var none model.TestDatum
	now := time.Now()
	// The same checks the authoring tool runs, so a bad requirement fails
	// here with the message QA saw there, before PSS is called.
	if errs := dict.ValidateRequirement(req, now); len(errs) > 0 {
		msgs := make([]string, len(errs))
		for i, e := range errs {
			msgs[i] = e.Error()
		}
		return none, errors.New(strings.Join(msgs, "; "))
	}
	origin, destination, _ := dictionary.SplitRoute(req.Route)
	cabin, _ := dict.Vocab(dictionary.VocabCabin).Term(req.Cabin)
	bookingClass := cabin.Attrs["booking_class"]

	passengers, err := buildPassengers(req.Passengers, testCaseKey)
	if err != nil {
		return none, err
	}

	depart, err := reldate.Parse(req.Depart, now)
	if err != nil {
		return none, fmt.Errorf("requirement.depart: %w", err)
	}

	bookingReq := pss.CreateBookingRequest{
		PassengerID:  "tdms-generated",
		Origin:       origin,
		Destination:  destination,
		Date:         depart.Format("2006-01-02"),
		Status:       "confirmed",
		BookingClass: bookingClass,
		Passengers:   passengers,
	}

	if req.TripType == "round_trip" {
		if req.Return == "" {
			return none, fmt.Errorf("trip_type is round_trip but requirement.return is not set")
		}
		ret, err := reldate.Parse(req.Return, now)
		if err != nil {
			return none, fmt.Errorf("requirement.return: %w", err)
		}
		bookingReq.ReturnDate = ret.Format("2006-01-02")
		bookingReq.ReturnBookingClass = bookingClass
	}

	booking, err := g.PSS.CreateBooking(ctx, bookingReq)
	if err != nil {
		return none, fmt.Errorf("creating booking: %w", err)
	}
	// PSS files the booking under the names TDMS sent, so the lead
	// passenger's last name is known without another lookup.
	booked := model.TestDatum{PNR: booking.PNR, LastName: passengers[0].LastName}
	route := origin + "→" + destination + " " + bookingReq.Date
	if bookingReq.ReturnDate != "" {
		route += " / return " + bookingReq.ReturnDate
	}
	g.logf("Booking created on PSS: PNR %s (%s, class %s, %d passenger(s), lead last name %s)",
		booking.PNR, route, bookingClass, len(passengers), booked.LastName)
	if onBooked != nil {
		if err := onBooked(booked); err != nil {
			return booked, fmt.Errorf("recording booked PNR %s: %w", booking.PNR, err)
		}
	}

	if req.Ticketed {
		g.logf("Capturing payment of $%.2f for %s", booking.Price, booking.PNR)
		if err := g.PSS.ProcessPayment(ctx, booking.PNR, booking.Price); err != nil {
			return booked, fmt.Errorf("paying for booking %s: %w", booking.PNR, err)
		}
		g.logf("Payment captured; issuing ticket(s) for %s", booking.PNR)
		if err := g.PSS.IssueTicket(ctx, booking.PNR); err != nil {
			return booked, fmt.Errorf("issuing ticket for booking %s: %w", booking.PNR, err)
		}
	}

	if req.Ticketed {
		g.logf("Ticket(s) issued for %s", booking.PNR)
	}
	return booked, nil
}

// buildPassengers turns the requirement's {type: count} map into PSS
// passenger records with deterministic, synthetic identities.
func buildPassengers(counts map[string]int, testCaseKey string) ([]pss.PassengerInput, error) {
	slug := slugify(testCaseKey)
	types := make([]string, 0, len(counts))
	for pType := range counts {
		types = append(types, pType)
	}
	sort.Strings(types)

	var passengers []pss.PassengerInput
	for _, pType := range types {
		count := counts[pType]
		if count <= 0 {
			continue
		}
		for i := 0; i < count; i++ {
			suffix := string(rune('A' + i))
			passengers = append(passengers, pss.PassengerInput{
				FirstName:     "Tdms",
				LastName:      capitalize(strings.ToLower(pType)) + suffix,
				Email:         fmt.Sprintf("tdms.%s.%s%s@tdms.local", slug, strings.ToLower(pType), suffix),
				PassengerType: pType,
			})
		}
	}
	if len(passengers) == 0 {
		return nil, fmt.Errorf("requirement.passengers has no passengers with count > 0")
	}
	return passengers, nil
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func slugify(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteRune('-')
		}
	}
	return b.String()
}
