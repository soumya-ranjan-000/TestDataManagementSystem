package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/soumya-ranjan-000/tdms/internal/authoring"
	"github.com/soumya-ranjan-000/tdms/internal/dictionary"
	"github.com/soumya-ranjan-000/tdms/internal/ingest"
	"github.com/soumya-ranjan-000/tdms/internal/llm"
	"github.com/soumya-ranjan-000/tdms/internal/qmetry"
	"github.com/soumya-ranjan-000/tdms/internal/storage"
)

// The AI authoring tool: QA picks or pastes a test case, the LLM proposes
// its test data (every value checked by code), QA edits the form, and
// Generate renders the canonical TDMS block to paste into the test case.
// Nothing is stored: every step posts what the next one needs.

var authorDict = dictionary.Seed()

type authorData struct {
	LLM    string // provider and model, "" when no LLM is configured
	Source authorSource
	Q      string
	Picks  []storage.TestCaseRow
	Work   *authorWork
}

// authorSource is the test case text being authored for.
type authorSource struct {
	TCID     string // TDMS test case id, when picked from the mirror
	Key      string
	Text     string
	RawBlock string // the test case's current TDMS block, if any
	Error    string
}

// authorWork is the form, with where each value came from and, after
// Generate, the result.
type authorWork struct {
	Opts     authorOptions
	Form     authoring.Form
	Prov     map[string]authoring.Provenance
	Errors   map[string]string
	Other    []string // errors not tied to one form field
	Warnings []string
	Notes    []string
	Message  string
	Now      time.Time

	TCID, Key string
	Result    *authoring.Result
	Compare   string // how the result compares with the current block
}

type authorOptions struct {
	Airlines, TripTypes, Cabins, Passengers, Statuses, Airports []dictionary.Term
	StatusRule, CheckinRule                                     dictionary.RuleTemplate
	DictVersion                                                 string
}

func newAuthorOptions() authorOptions {
	d := authorDict
	status, _ := d.RuleTemplate(dictionary.RuleBookingStatus)
	checkin, _ := d.RuleTemplate(dictionary.RuleCheckinWindow)
	return authorOptions{
		Airlines:    d.Vocab(dictionary.VocabAirline).Terms,
		TripTypes:   d.Vocab(dictionary.VocabTripType).Terms,
		Cabins:      d.Vocab(dictionary.VocabCabin).Terms,
		Passengers:  d.Vocab(dictionary.VocabPassengerType).Terms,
		Statuses:    d.Vocab(dictionary.VocabBookingStatus).Terms,
		Airports:    d.Vocab(dictionary.VocabAirport).Terms,
		StatusRule:  status,
		CheckinRule: checkin,
		DictVersion: d.Version,
	}
}

func (s *Server) llmName() string {
	if s.llm == nil {
		return ""
	}
	return s.llm.Describe()
}

// author is the page. ?tc=<id> opens it on a synced test case.
func (s *Server) author(w http.ResponseWriter, r *http.Request) {
	d := authorData{LLM: s.llmName()}
	if id := r.URL.Query().Get("tc"); id != "" {
		d.Source = s.loadSource(r.Context(), sessionFrom(r).repo, id)
	}
	s.render(w, r, http.StatusOK, "author", page{Title: "Author test data", Active: "author", Data: d})
}

// authorPick searches synced test cases to author for.
func (s *Server) authorPick(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) > 200 {
		q = q[:200]
	}
	d := authorData{Q: q}
	if q != "" {
		rows, _, err := sessionFrom(r).repo.TestCasePage(r.Context(),
			storage.TestCaseQuery{Search: q, Filter: storage.FilterAll, Limit: 8})
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		d.Picks = rows
	}
	s.renderFragment(w, r, "author", "picks", page{Data: d})
}

// authorSource loads a synced test case's text from QMetry.
func (s *Server) authorSource(w http.ResponseWriter, r *http.Request) {
	d := authorData{LLM: s.llmName(), Source: s.loadSource(r.Context(), sessionFrom(r).repo, r.URL.Query().Get("tc"))}
	s.renderFragment(w, r, "author", "source", page{Data: d})
}

func (s *Server) loadSource(ctx context.Context, repo *storage.TeamRepo, id string) authorSource {
	if !uuidPattern.MatchString(id) {
		return authorSource{Error: "That test case doesn't exist."}
	}
	detail, err := repo.TestCaseDetail(ctx, id)
	if errors.Is(err, storage.ErrNotFound) {
		return authorSource{Error: "That test case doesn't exist."}
	}
	if err != nil {
		return authorSource{Error: "Couldn't load the test case: " + err.Error()}
	}
	src := authorSource{TCID: detail.ID, Key: detail.Key, RawBlock: detail.RawBlock}
	if s.qmetry == nil {
		src.Error = "QMetry isn't configured, so the test case text can't be fetched. Paste it instead."
		return src
	}
	content, err := s.qmetry.GetTestCaseContent(ctx, detail.TCMTestCaseID, detail.Version)
	if err != nil {
		src.Error = "Couldn't fetch the test case from QMetry: " + err.Error()
		return src
	}
	src.Text = sourceFromQMetry(content).Text()
	return src
}

func sourceFromQMetry(c *qmetry.TestCaseContent) authoring.Source {
	src := authoring.Source{Key: c.Key, Summary: c.Summary, Description: c.Description, Precondition: c.Precondition}
	steps := append([]qmetry.TestStep(nil), c.Steps...)
	sort.SliceStable(steps, func(i, j int) bool { return steps[i].SeqNo < steps[j].SeqNo })
	for _, st := range steps {
		src.Steps = append(src.Steps, authoring.Step{Action: st.StepDetails, Data: st.TestData, Expected: st.ExpectedResult})
	}
	return src
}

// authorStart fills the form: from the LLM (mode=ai), from the test
// case's current block (mode=existing), or with defaults (mode=manual).
func (s *Server) authorStart(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad form.", http.StatusBadRequest)
		return
	}
	text := r.PostFormValue("source")
	work := &authorWork{Opts: newAuthorOptions(), Now: time.Now(), TCID: r.PostFormValue("tc"), Key: r.PostFormValue("key")}
	fail := func(msg string) {
		work.Message = msg
		work.Other = []string{msg}
		work.Form, work.Prov = authoring.Defaults(authorDict), map[string]authoring.Provenance{}
		s.renderFragment(w, r, "author", "work", page{Data: work})
	}

	switch r.PostFormValue("mode") {
	case "ai":
		if s.llm == nil {
			fail("No LLM is configured. Fill the form manually, or ask the operator to set LLM_PROVIDER.")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), llm.DefaultTimeout)
		defer cancel()
		draft, err := authoring.Extract(ctx, s.llm, authorDict, authoring.Source{Description: text})
		if err != nil {
			fail("The AI couldn't read this test case: " + err.Error())
			return
		}
		work.Form, work.Prov, work.Warnings, work.Notes = draft.Form, draft.Provenance, draft.Warnings, draft.Notes
		work.Message = "Filled by " + s.llm.Describe() + ". Check every field, especially any not marked \"From test case\"."
	case "existing":
		src := s.loadSource(r.Context(), sessionFrom(r).repo, work.TCID)
		block, err := qmetry.ParseBlock(src.RawBlock)
		if src.RawBlock == "" || err != nil {
			fail("This test case has no readable TDMS block to edit.")
			return
		}
		form, err := authoring.FormFromBlock(authorDict, *block)
		if err != nil {
			fail("The current TDMS block can't be loaded into the form: " + err.Error())
			return
		}
		work.Form, work.Prov = form, map[string]authoring.Provenance{}
		for _, k := range provKeys {
			work.Prov[k] = authoring.Provenance{Kind: authoring.ProvExisting}
		}
		work.Message = "Loaded from the test case's current TDMS block."
	default:
		d := authoring.ManualDraft(authorDict)
		work.Form, work.Prov = d.Form, d.Provenance
		work.Message = "Defaults filled in. Set each field to what the test needs."
	}
	s.renderFragment(w, r, "author", "work", page{Data: work})
}

// authorGenerate validates the edited form and renders its YAML.
func (s *Server) authorGenerate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad form.", http.StatusBadRequest)
		return
	}
	work := &authorWork{Opts: newAuthorOptions(), Now: time.Now(), TCID: r.PostFormValue("tc"), Key: r.PostFormValue("key")}
	work.Form, work.Prov = parseAuthorForm(r)
	work.Warnings = r.PostForm["warning"]
	work.Notes = r.PostForm["note"]

	res, err := authoring.Generate(authorDict, work.Form, work.Now)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	work.Errors = map[string]string{}
	for _, e := range res.Errors {
		key := formErrorKey(e.Field)
		if key == "" {
			work.Other = append(work.Other, e.Error())
			continue
		}
		if prev := work.Errors[key]; prev != "" {
			work.Errors[key] = prev + "; " + e.Message
		} else {
			work.Errors[key] = e.Message
		}
	}
	if len(res.Errors) == 0 {
		work.Result = &res
		work.Compare = s.compareWithCurrent(r.Context(), sessionFrom(r).repo, work.TCID, res)
	}
	s.renderFragment(w, r, "author", "work", page{Data: work})
}

// compareWithCurrent says whether pasting the result changes the test
// case's block in a way TDMS will act on (a hash change regenerates PNRs).
func (s *Server) compareWithCurrent(ctx context.Context, repo *storage.TeamRepo, tcID string, res authoring.Result) string {
	if !uuidPattern.MatchString(tcID) {
		return ""
	}
	detail, err := repo.TestCaseDetail(ctx, tcID)
	if err != nil || detail.RawBlock == "" {
		return ""
	}
	current, err := qmetry.ParseBlock(detail.RawBlock)
	if err != nil {
		return "The test case's current block doesn't parse; pasting this replaces it."
	}
	a, errA := ingest.Hash(current)
	b, errB := ingest.Hash(&res.Block)
	if errA != nil || errB != nil {
		return ""
	}
	if a == b {
		return "Same as the test case's current block: pasting it changes nothing, and TDMS keeps the current PNRs."
	}
	// Same meaning but written differently (key order, rule order, case):
	// still a hash change, so say so rather than call it a real change.
	if form, err := authoring.FormFromBlock(authorDict, *current); err == nil {
		canonical := form.Block(authorDict)
		if c, err := ingest.Hash(&canonical); err == nil && c == b {
			return "Same meaning as the test case's current block, written in canonical form. Pasting it still changes the stored block, so the next scan makes new PNRs. If nothing needs to change, keep the current block."
		}
	}
	return "Differs from the test case's current block: once pasted, the next scan retires the current PNRs and makes new ones."
}

var provKeys = []string{authoring.KeyAirline, authoring.KeyTripType, authoring.KeyRoute, authoring.KeyPassengers,
	authoring.KeyDepart, authoring.KeyReturn, authoring.KeyCabin, authoring.KeyTicketed, authoring.KeyClass,
	authoring.KeyBookingStatus, authoring.KeyCheckinWindow}

// formErrorKey maps a validation error's field to the form section that
// shows it.
func formErrorKey(field string) string {
	switch {
	case strings.HasPrefix(field, "requirement.ancillaries"):
		return ""
	case strings.HasPrefix(field, "requirement."):
		return strings.TrimPrefix(field, "requirement.")
	case field == authoring.FieldClass:
		return authoring.KeyClass
	case field == authoring.FieldBookingStatus:
		return authoring.KeyBookingStatus
	case field == authoring.FieldCheckinWindow:
		return authoring.KeyCheckinWindow
	}
	return ""
}

// parseAuthorForm reads the form controls, and the provenance the form
// carries along in hidden fields so badges survive a Generate.
func parseAuthorForm(r *http.Request) (authoring.Form, map[string]authoring.Provenance) {
	v := r.PostForm
	num := func(name string) int {
		n, _ := strconv.Atoi(strings.TrimSpace(v.Get(name)))
		return n
	}
	f := authoring.Form{
		Airline:      v.Get("airline"),
		TripType:     v.Get("trip_type"),
		Origin:       strings.ToUpper(strings.TrimSpace(v.Get("origin"))),
		Destination:  strings.ToUpper(strings.TrimSpace(v.Get("destination"))),
		Passengers:   map[string]int{},
		Depart:       authoring.RelDate{Amount: num("depart_amount"), Unit: v.Get("depart_unit")},
		Return:       authoring.RelDate{Amount: num("return_amount"), Unit: v.Get("return_unit")},
		Cabin:        v.Get("cabin"),
		Ticketed:     v.Get("ticketed") == "on",
		Class:        v.Get("class"),
		StatusRule:   v.Get("status_rule") == "on",
		ValidWhen:    v["valid_when"],
		ConsumedWhen: v.Get("consumed_when"),
		CheckinRule:  v.Get("checkin_rule") == "on",
		OpensHrs:     num("opens_hrs"),
		ClosesHrs:    num("closes_hrs"),
	}
	for _, t := range authorDict.Vocab(dictionary.VocabPassengerType).Terms {
		if n := num("pax_" + t.Code); n != 0 {
			f.Passengers[t.Code] = n
		}
	}
	for _, t := range authorDict.Vocab(dictionary.VocabAncillary).Terms {
		if a := v.Get("anc_" + t.Code); a != "" {
			if f.Ancillaries == nil {
				f.Ancillaries = map[string]string{}
			}
			f.Ancillaries[t.Code] = a
		}
	}
	prov := map[string]authoring.Provenance{}
	for _, k := range provKeys {
		kind := v.Get("prov_" + k + "_kind")
		if kind == "" {
			continue
		}
		p := authoring.Provenance{Kind: kind, Evidence: v.Get("prov_" + k + "_evidence"), Note: v.Get("prov_" + k + "_note")}
		// A value QA changed is theirs now, whatever filled it first.
		if kind != authoring.ProvEdited && v.Get("prov_"+k+"_value") != f.FieldValue(k) {
			p = authoring.Provenance{Kind: authoring.ProvEdited}
		}
		prov[k] = p
	}
	return f, prov
}

// relDatePreview shows roughly which date a relative date lands on today.
func relDatePreview(now time.Time, amount int, unit string) string {
	if amount <= 0 {
		return ""
	}
	days := amount
	if unit == "w" {
		days *= 7
	}
	return fmt.Sprintf("≈ %s if made today", now.AddDate(0, 0, days).Format("Mon, 2 Jan 2006"))
}
