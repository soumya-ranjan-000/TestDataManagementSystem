package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/soumya-ranjan-000/tdms/internal/authoring"
	"github.com/soumya-ranjan-000/tdms/internal/dictionary"
)

var (
	inputTag  = regexp.MustCompile(`<input\b[^>]*>`)
	selectTag = regexp.MustCompile(`(?s)<select\b([^>]*)>(.*?)</select>`)
	optionTag = regexp.MustCompile(`<option\b[^>]*>`)
	attrPair  = regexp.MustCompile(`([a-zA-Z_:-]+)(?:="([^"]*)")?`)
)

func attrs(tag string) map[string]string {
	m := map[string]string{}
	tag = strings.TrimSuffix(strings.TrimPrefix(tag, "<"), ">")
	for _, a := range attrPair.FindAllStringSubmatch(tag, -1)[1:] {
		m[a[1]] = html.UnescapeString(a[2])
	}
	return m
}

// formValues collects what a browser would submit for the form in body.
func formValues(body string) url.Values {
	v := url.Values{}
	for _, tag := range inputTag.FindAllString(body, -1) {
		a := attrs(tag)
		name := a["name"]
		if name == "" {
			continue
		}
		switch a["type"] {
		case "radio", "checkbox":
			if _, checked := a["checked"]; checked {
				value, ok := a["value"]
				if !ok {
					value = "on"
				}
				v.Add(name, value)
			}
		default:
			v.Add(name, a["value"])
		}
	}
	for _, m := range selectTag.FindAllStringSubmatch(body, -1) {
		name := attrs("<select" + m[1] + ">")["name"]
		options := optionTag.FindAllString(m[2], -1)
		chosen := ""
		for i, o := range options {
			a := attrs(o)
			if _, sel := a["selected"]; sel || (i == 0 && chosen == "") {
				chosen = a["value"]
			}
		}
		v.Set(name, chosen)
	}
	return v
}

func renderWork(t *testing.T, work *authorWork) string {
	t.Helper()
	pages, err := parsePages()
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	(&Server{pages: pages}).renderFragment(rec, httptest.NewRequest("GET", "/", nil), "author", "work", page{Data: work})
	return rec.Body.String()
}

func sampleForm() authoring.Form {
	return authoring.Form{
		Airline: "BA", TripType: "round_trip", Origin: "AUH", Destination: "LHR",
		Passengers: map[string]int{"ADT": 2, "INF": 1},
		Depart:     authoring.RelDate{Amount: 3, Unit: "w"}, Return: authoring.RelDate{Amount: 40, Unit: "d"},
		Cabin: "business", Ticketed: true, Class: "OWNED",
		StatusRule: true, ValidWhen: []string{"CONFIRMED", "TICKETED"}, ConsumedWhen: "REFUNDED",
		CheckinRule: true, OpensHrs: 24, ClosesHrs: 1,
		Ancillaries: map[string]string{"seat": "none", "baggage": "none", "lounge": "none"},
	}
}

// TestAuthorFormRoundTrips renders the form, submits what a browser would,
// and checks the handler reads back exactly the form it rendered: the
// template's field names and the parser agree.
func TestAuthorFormRoundTrips(t *testing.T) {
	f := sampleForm()
	prov := map[string]authoring.Provenance{
		authoring.KeyCabin: {Kind: authoring.ProvExtracted, Evidence: "in business class"},
		authoring.KeyRoute: {Kind: authoring.ProvInferred, Evidence: "Abu Dhabi to London"},
	}
	body := renderWork(t, &authorWork{Opts: newAuthorOptions(), Form: f, Prov: prov, Now: time.Now(), TCID: "t1", Key: "ACP-TC-1"})

	req := httptest.NewRequest(http.MethodPost, "/author/generate", strings.NewReader(formValues(body).Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := req.ParseForm(); err != nil {
		t.Fatal(err)
	}
	got, gotProv := parseAuthorForm(req)
	if !reflect.DeepEqual(got, f) {
		t.Fatalf("form didn't round-trip:\n got %+v\nwant %+v", got, f)
	}
	if !reflect.DeepEqual(gotProv, prov) {
		t.Fatalf("provenance didn't round-trip: %+v", gotProv)
	}

	// Editing a filled field turns its badge into "Edited".
	req.PostForm.Set("cabin", "first")
	_, gotProv = parseAuthorForm(req)
	if gotProv[authoring.KeyCabin].Kind != authoring.ProvEdited || gotProv[authoring.KeyRoute].Kind != authoring.ProvInferred {
		t.Fatalf("edit not detected: %+v", gotProv)
	}
}

func TestAuthorWorkShowsResultAndErrors(t *testing.T) {
	dict := dictionary.Seed()
	f := sampleForm()
	res, err := authoring.Generate(dict, f, time.Now())
	if err != nil || len(res.Errors) > 0 {
		t.Fatal(err, res.Errors)
	}
	body := renderWork(t, &authorWork{Opts: newAuthorOptions(), Form: f, Now: time.Now(), Key: "ACP-TC-1",
		Prov:     map[string]authoring.Provenance{authoring.KeyDepart: {Kind: authoring.ProvDefault, Note: "The AI suggested 5 days <b>"}},
		Warnings: []string{"needs a seat"}, Notes: []string{"model note"}, Result: &res,
		Compare: "Differs from the test case's current block"})
	for _, want := range []string{`id="author-yaml"`, "route: AUH-LHR", "Please confirm:", `data-copy="author-yaml"`,
		"needs a seat", "model note", "Default", "The AI suggested 5 days &lt;b&gt;", "Differs from", "ACP-TC-1",
		"≈ "} {
		if !strings.Contains(body, want) {
			t.Errorf("work fragment missing %q", want)
		}
	}

	f.Destination = ""
	body = renderWork(t, &authorWork{Opts: newAuthorOptions(), Form: f, Now: time.Now(),
		Errors: map[string]string{"route": "enter both origin and destination"}, Other: []string{"general problem"}})
	for _, want := range []string{"has-error", "enter both origin and destination", "general problem"} {
		if !strings.Contains(body, want) {
			t.Errorf("error rendering missing %q", want)
		}
	}
	if strings.Contains(body, `id="author-yaml"`) {
		t.Error("YAML shown without a result")
	}
}

func TestFormErrorKeys(t *testing.T) {
	cases := map[string]string{
		"requirement.route":            "route",
		"requirement.passengers":       "passengers",
		"validity.booking_status":      "booking_status",
		"validity.checkin_window":      "checkin_window",
		"validity.class":               "class",
		"requirement.ancillaries.seat": "",
	}
	for field, want := range cases {
		if got := formErrorKey(field); got != want {
			t.Errorf("formErrorKey(%q) = %q, want %q", field, got, want)
		}
	}
}
