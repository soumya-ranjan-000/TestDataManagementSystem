package web

import (
	"strings"
	"testing"
	"time"

	"github.com/soumya-ranjan-000/tdms/internal/dictionary"
)

// The reference page is only trustworthy if it is built from the live
// dictionary, so these tests check it reports what the dictionary holds
// rather than a copy that can go stale.
func TestDictionaryReference(t *testing.T) {
	now := time.Date(2026, 10, 6, 9, 0, 0, 0, time.UTC)
	d := dictionaryReference(authorDict, now)

	if d.Problem != "" {
		t.Fatalf("the page's own example block no longer validates: %s", d.Problem)
	}
	if d.Version != authorDict.Version {
		t.Errorf("version %q, want %q", d.Version, authorDict.Version)
	}
	for _, want := range []string{"requirement:", "route: AUH-LHR", "depart: T+90d", "return: T+97d",
		"ticketed: true", "class: OWNED", "booking_status:", "checkin_window:"} {
		if !strings.Contains(d.Example, want) {
			t.Errorf("example block missing %q:\n%s", want, d.Example)
		}
	}
	if !strings.Contains(d.ReadBack, "round trip") {
		t.Errorf("read-back doesn't describe the example: %q", d.ReadBack)
	}

	// Every field, operator and rule template the dictionary defines is listed.
	if len(d.Fields) != len(authorDict.Fields) || len(d.Ops) != len(authorDict.Operators) {
		t.Errorf("listed %d fields and %d operators, dictionary has %d and %d",
			len(d.Fields), len(d.Ops), len(authorDict.Fields), len(authorDict.Operators))
	}
	if len(d.Rules) != len(authorDict.Rules) {
		t.Errorf("listed %d rule templates, dictionary has %d", len(d.Rules), len(authorDict.Rules))
	}
	// And every vocabulary, so a new one can't be added without appearing here.
	if len(d.Vocabs) != len(authorDict.Vocabularies) {
		var listed []string
		for _, v := range d.Vocabs {
			listed = append(listed, v.Name)
		}
		t.Errorf("listed vocabularies %v, dictionary has %d", listed, len(authorDict.Vocabularies))
	}
	for _, v := range d.Vocabs {
		if len(v.Terms) == 0 {
			t.Errorf("vocabulary %q came back empty — is its name still a dictionary key?", v.Name)
		}
	}

	// The passenger limits are read off the dictionary, not retyped.
	var pax refField
	for _, f := range d.Req {
		if f.Key == "passengers" {
			pax = f
		}
	}
	limits := strings.Join(pax.Limits, " ")
	if !strings.Contains(limits, "9 passengers") {
		t.Errorf("passenger limits don't mention the cap of %d: %q", dictionary.MaxPassengers, limits)
	}
	for _, code := range []string{"ADT", "STU", "SEN"} {
		if !strings.Contains(limits, code) {
			t.Errorf("passenger limits don't list %s as counting for an adult: %q", code, limits)
		}
	}

	// Relative dates are resolved against the given moment, so the page
	// shows a real date rather than the grammar twice.
	for _, want := range []string{"Wed, 7 Oct 2026", "Thu, 5 Nov 2026", "Tue, 29 Dec 2026"} {
		found := false
		for _, ex := range d.Dates {
			if ex.Resolves == want {
				found = true
			}
		}
		if !found {
			t.Errorf("no relative-date example resolves to %s: %+v", want, d.Dates)
		}
	}
}
