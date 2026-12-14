package dictionary

// Seed returns the v1.2.0 dictionary: only the fields and operators today's
// two rule templates (booking_status, checkin_window) actually reference.
// A PNR has hundreds of attributes; this deliberately catalogues none of
// them upfront, per "Seeded narrow".
//
// v1.1.0 widened booking.status to PSS's full status set. Cancelling a
// ticketed booking lands on REFUNDED, not CANCELLED, so a cancel test on a
// ticketed PNR needs `consumed_when: REFUNDED` to be expressible.
//
// v1.2.0 added the authoring vocabularies (trip types, cabins, passenger
// types, airlines, airports, ancillaries) and the rule-template metadata the
// AI authoring tool builds its form and LLM schema from. The airline,
// airport and passenger-type lists mirror what PSS itself accepts.
func Seed() *Dictionary {
	statuses := bookingStatuses()
	return &Dictionary{
		Version: "1.2.0",
		Fields: map[string]Field{
			"booking.status": {
				Path:          "booking.status",
				Type:          TypeEnum,
				AllowedValues: statuses.Codes(),
			},
			"segment.travel_date": {
				Path: "segment.travel_date",
				Type: TypeDatetime,
			},
		},
		Operators: map[string]Operator{
			"equals": {Name: "equals", AppliesTo: []DataType{TypeEnum, TypeString}},
			"in":     {Name: "in", AppliesTo: []DataType{TypeEnum, TypeString}},
			"before": {Name: "before", AppliesTo: []DataType{TypeDatetime}},
			"after":  {Name: "after", AppliesTo: []DataType{TypeDatetime}},
			"within": {Name: "within", AppliesTo: []DataType{TypeDatetime}},
		},
		Vocabularies: map[string]Vocabulary{
			VocabBookingStatus: statuses,
			VocabTripType: {
				Name: VocabTripType, Label: "Trip type", Strict: true,
				Terms: []Term{
					{Code: "one_way", Label: "One way", Help: "A single outbound journey, no return flight."},
					{Code: "round_trip", Label: "Round trip", Help: "Outbound and return flights on one booking; needs a return date."},
				},
			},
			VocabCabin: {
				Name: VocabCabin, Label: "Cabin", Strict: true,
				Terms: []Term{
					{Code: "economy", Label: "Economy", Help: "Economy class (booking class Y).", Attrs: map[string]string{"booking_class": "Y"}},
					{Code: "premium_economy", Label: "Premium economy", Help: "Premium economy class (booking class W).", Attrs: map[string]string{"booking_class": "W"}},
					{Code: "business", Label: "Business", Help: "Business class (booking class J).", Attrs: map[string]string{"booking_class": "J"}},
					{Code: "first", Label: "First", Help: "First class (booking class F).", Attrs: map[string]string{"booking_class": "F"}},
				},
			},
			VocabPassengerType: {
				Name: VocabPassengerType, Label: "Passengers", Strict: true,
				Help: "At most 9 passengers; at least one adult, student or senior; no more infants than adults.",
				Terms: []Term{
					{Code: "ADT", Label: "Adult", Help: "Adult, 12 years or older.", Attrs: map[string]string{"adult": "true"}},
					{Code: "CHD", Label: "Child", Help: "Child, 2 to 11 years."},
					{Code: "INF", Label: "Infant", Help: "Infant under 2, travelling on an adult's lap."},
					{Code: "STU", Label: "Student", Help: "Student fare passenger (counts as an adult).", Attrs: map[string]string{"adult": "true"}},
					{Code: "SEN", Label: "Senior", Help: "Senior citizen (counts as an adult).", Attrs: map[string]string{"adult": "true"}},
				},
			},
			VocabAirline: {
				Name: VocabAirline, Label: "Airline", Strict: true,
				Terms: []Term{
					{Code: "EK", Label: "Emirates"},
					{Code: "EY", Label: "Etihad Airways"},
					{Code: "AI", Label: "Air India"},
					{Code: "BA", Label: "British Airways"},
					{Code: "SQ", Label: "Singapore Airlines"},
					{Code: "AF", Label: "Air France"},
					{Code: "AA", Label: "American Airlines"},
					{Code: "UA", Label: "United Airlines"},
					{Code: "DL", Label: "Delta Air Lines"},
					{Code: "VS", Label: "Virgin Atlantic"},
					{Code: "WN", Label: "Southwest Airlines"},
					{Code: "6E", Label: "IndiGo"},
				},
			},
			VocabAirport: {
				Name: VocabAirport, Label: "Airport",
				Help: "Suggestions only: any 3-letter IATA code is accepted.",
				Terms: []Term{
					{Code: "AUH", Label: "Abu Dhabi"},
					{Code: "DXB", Label: "Dubai"},
					{Code: "LHR", Label: "London Heathrow"},
					{Code: "CDG", Label: "Paris Charles de Gaulle"},
					{Code: "JFK", Label: "New York JFK"},
					{Code: "LAX", Label: "Los Angeles"},
					{Code: "SFO", Label: "San Francisco"},
					{Code: "SIN", Label: "Singapore Changi"},
					{Code: "BLR", Label: "Bangalore"},
					{Code: "DEL", Label: "Delhi"},
					{Code: "BOM", Label: "Mumbai"},
				},
			},
			VocabAncillary: {
				Name: VocabAncillary, Label: "Ancillaries", Strict: true,
				Help: "Ancillary generation isn't built yet, so every ancillary must be none.",
				Terms: []Term{
					{Code: "seat", Label: "Seat selection"},
					{Code: "baggage", Label: "Extra baggage"},
					{Code: "lounge", Label: "Lounge access"},
				},
			},
		},
		Rules: ruleTemplates(),
	}
}

func bookingStatuses() Vocabulary {
	return Vocabulary{
		Name: VocabBookingStatus, Label: "Booking status", Strict: true,
		Terms: []Term{
			{Code: "HELD", Label: "Held", Help: "Booking held, not yet confirmed or paid."},
			{Code: "CONFIRMED", Label: "Confirmed", Help: "Booking confirmed, not yet ticketed."},
			{Code: "TICKETED", Label: "Ticketed", Help: "Paid and ticket issued."},
			{Code: "CHECKED_IN", Label: "Checked in", Help: "Passenger has checked in."},
			{Code: "BOARDED", Label: "Boarded", Help: "Passenger has boarded."},
			{Code: "FLOWN", Label: "Flown", Help: "Flight has been flown."},
			{Code: "CANCELLED", Label: "Cancelled", Help: "Booking cancelled (unticketed)."},
			{Code: "REFUNDED", Label: "Refunded", Help: "Ticketed booking cancelled and refunded."},
		},
	}
}
