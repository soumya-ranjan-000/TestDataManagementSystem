package ingest

import (
	"testing"

	"github.com/soumya-ranjan-000/tdms/internal/qmetry"
)

// TestHashIsStable pins the hash of a known block. Every stored slot is
// keyed on this hash, so any change to how a Block marshals (a new
// MarshalYAML, a renamed field) would mark every test case as changed
// and regenerate all their PNRs on the next scan.
func TestHashIsStable(t *testing.T) {
	block, err := qmetry.ParseBlock(`requirement:
  airline: EK
  trip_type: round_trip
  passengers: {ADT: 1}
  route: AUH-LHR
  depart: T+90d
  return: T+97d
  cabin: economy
  ticketed: true
  ancillaries: {seat: none}
validity:
  class: OWNED
  rules:
    - checkin_window: { opens_hrs: 48, closes_hrs: 2 }
    - booking_status: { valid_when: [CONFIRMED, TICKETED], consumed_when: CANCELLED }
`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Hash(block)
	if err != nil {
		t.Fatal(err)
	}
	const want = "7542458ace600977a66fab23fa892d83f80c70847a556051a8e550e99d83863a"
	if got != want {
		t.Fatalf("block hash changed: got %s, want %s", got, want)
	}
}
