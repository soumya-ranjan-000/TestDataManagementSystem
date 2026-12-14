package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/soumya-ranjan-000/tdms/internal/scheduler"
	"github.com/soumya-ranjan-000/tdms/internal/storage"
)

// notices are the fixed confirmation messages a redirect can ask for via
// ?notice=, so no user-supplied text is ever echoed from a URL.
var notices = map[string]string{
	"password":     "Your password was changed.",
	"integration":  "Integration settings saved.",
	"environments": "Environments saved.",
	"schedule":     "Run schedule saved.",
	"recipients":   "Report recipients saved.",
}

func notice(r *http.Request) string { return notices[r.URL.Query().Get("notice")] }

type dashboardData struct {
	Stats    []storage.EnvStats
	Runs     []storage.Run
	Problems []storage.RunItem
	NextRun  *time.Time
}

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	repo := sessionFrom(r).repo
	ctx := r.Context()
	team, err := repo.Settings(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	var d dashboardData
	if d.Stats, err = repo.EnvStats(ctx); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Runs, err = repo.Runs(ctx, 5); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Problems, err = repo.RecentProblems(ctx, 10); err != nil {
		s.serverError(w, r, err)
		return
	}
	if loc, err := time.LoadLocation(team.Timezone); err == nil {
		if next, ok := scheduler.Next(team.RunTimes, loc, time.Now()); ok {
			d.NextRun = &next
		}
	}
	s.render(w, r, http.StatusOK, "dashboard", page{Title: "Dashboard", Active: "dashboard", Team: team, Notice: notice(r), Data: d})
}

// testCaseAction queues a run over the selected slots: validate (report
// only), heal (fix only what's invalid) or regenerate (force fresh PNRs).
func (s *Server) testCaseAction(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	modes := map[string]storage.RunMode{
		"validate": storage.ModeCheck, "heal": storage.ModeHeal, "regenerate": storage.ModeRegenerate,
	}
	mode, ok := modes[r.FormValue("action")]
	if !ok {
		http.Error(w, "unknown action", http.StatusBadRequest)
		return
	}
	var requested []string
	for _, id := range r.Form["slot_id"] {
		if uuidPattern.MatchString(id) {
			requested = append(requested, id)
		}
	}
	owned, err := sess.repo.OwnedSlotIDs(r.Context(), requested)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if len(owned) == 0 {
		// The page keeps the buttons disabled until something is selected,
		// so this only answers a request made without the UI.
		http.Error(w, "Select at least one test case with a TDMS block first.", http.StatusBadRequest)
		return
	}
	s.queueRun(w, r, mode, storage.RunScope{SlotIDs: owned})
}

type newScanData struct {
	Environments []storage.Environment
	Active       *storage.Run // the team's in-flight scan/heal, if any
}

func (s *Server) newScan(w http.ResponseWriter, r *http.Request) {
	repo := sessionFrom(r).repo
	envs, err := repo.Environments(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	active, err := s.activeRun(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	data := newScanData{Environments: envs, Active: active}
	s.render(w, r, http.StatusOK, "scan_new", page{Title: "Custom scan", Active: "scans", Data: data})
}

// activeRun returns the team's queued or running scan/heal, if any.
func (s *Server) activeRun(r *http.Request) (*storage.Run, error) {
	runs, err := sessionFrom(r).repo.Runs(r.Context(), 1)
	if err != nil || len(runs) == 0 {
		return nil, err
	}
	if runs[0].Status == storage.RunQueued || runs[0].Status == storage.RunRunning {
		return &runs[0], nil
	}
	return nil, nil
}

// runActive is the topbar badge's htmx poll: whether a scan/heal is
// running anywhere in the app, so the user never has to visit Runs or
// Custom scan to notice one.
func (s *Server) runActive(w http.ResponseWriter, r *http.Request) {
	active, err := s.activeRun(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.renderFragment(w, r, "runs", "badge", page{Data: active})
}

// startScan queues a folder- or environment-wide custom scan.
func (s *Server) startScan(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	mode := storage.RunMode(r.FormValue("mode"))
	if mode != storage.ModeCheck && mode != storage.ModeHeal {
		http.Error(w, "mode must be check or heal", http.StatusBadRequest)
		return
	}
	env := r.FormValue("environment")
	if env != "" {
		envs, err := sess.repo.Environments(r.Context())
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		found := false
		for _, e := range envs {
			found = found || e.Name == env
		}
		if !found {
			http.Error(w, "unknown environment", http.StatusBadRequest)
			return
		}
	}
	s.queueRun(w, r, mode, storage.RunScope{Environment: env})
}

func (s *Server) queueRun(w http.ResponseWriter, r *http.Request, mode storage.RunMode, scope storage.RunScope) {
	sess := sessionFrom(r)
	runID, err := sess.repo.CreateRun(r.Context(), mode, scope, &sess.user.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.wake()
	redirect(w, r, "/runs/"+runID)
}

// runsState is the runs table's paging state, carried in the URL so the
// back button, refresh and bookmarks keep the user's place.
type runsState struct {
	Page, Size int
}

func (st runsState) url(override func(*runsState)) string {
	s := st
	if override != nil {
		override(&s)
	}
	v := url.Values{}
	if s.Page > 1 {
		v.Set("page", strconv.Itoa(s.Page))
	}
	v.Set("size", strconv.Itoa(s.Size))
	return "/runs?" + v.Encode()
}

type runsData struct {
	State runsState
	Rows  []storage.Run
	Sizes []int

	Total, Page, Pages, From, To        int
	FirstURL, PrevURL, NextURL, LastURL string
}

func (s *Server) runs(w http.ResponseWriter, r *http.Request) {
	repo := sessionFrom(r).repo
	ctx := r.Context()

	st := runsState{Size: s.pageSize(w, r)}
	st.Page, _ = strconv.Atoi(r.URL.Query().Get("page"))
	st.Page = max(st.Page, 1)

	rows, total, err := repo.RunsPage(ctx, st.Size, (st.Page-1)*st.Size)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	pages := max((total+st.Size-1)/st.Size, 1)
	if st.Page > pages {
		// The page number is stale (e.g. runs since paged away): show the last page.
		st.Page = pages
		if rows, total, err = repo.RunsPage(ctx, st.Size, (st.Page-1)*st.Size); err != nil {
			s.serverError(w, r, err)
			return
		}
	}

	d := runsData{State: st, Rows: rows, Sizes: pageSizes, Total: total, Page: st.Page, Pages: pages}
	if total > 0 {
		d.From = (st.Page-1)*st.Size + 1
		d.To = d.From + len(rows) - 1
	}
	if st.Page > 1 {
		d.FirstURL = st.url(func(s *runsState) { s.Page = 1 })
		d.PrevURL = st.url(func(s *runsState) { s.Page-- })
	}
	if st.Page < pages {
		d.NextURL = st.url(func(s *runsState) { s.Page++ })
		d.LastURL = st.url(func(s *runsState) { s.Page = pages })
	}

	w.Header().Set("Vary", "HX-Request")
	p := page{Title: "Runs", Active: "runs", Data: d}
	if r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-History-Restore-Request") != "true" {
		s.renderFragment(w, r, "runs", "list", p)
		return
	}
	s.render(w, r, http.StatusOK, "runs", p)
}

type runData struct {
	Run   *storage.Run
	Items []storage.RunItem
	Live  bool // still queued or running: the page polls for updates
	Log   runLogData
}

func (s *Server) loadRun(w http.ResponseWriter, r *http.Request) (*runData, bool) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return nil, false
	}
	repo := sessionFrom(r).repo
	run, err := repo.Run(r.Context(), id)
	if errors.Is(err, storage.ErrNotFound) {
		http.NotFound(w, r)
		return nil, false
	}
	if err != nil {
		s.serverError(w, r, err)
		return nil, false
	}
	items, err := repo.Items(r.Context(), id)
	if err != nil {
		s.serverError(w, r, err)
		return nil, false
	}
	live := run.Status == storage.RunQueued || run.Status == storage.RunRunning
	return &runData{Run: run, Items: items, Live: live}, true
}

func (s *Server) runPage(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadRun(w, r)
	if !ok {
		return
	}
	logData, err := s.loadRunLog(r, d.Run)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Log = logData
	s.render(w, r, http.StatusOK, "run", page{Title: "Run " + d.Run.ID[:8], Active: "runs", Data: d})
}

// runLive is the htmx-polled fragment of a run's page.
func (s *Server) runLive(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadRun(w, r)
	if !ok {
		return
	}
	s.renderFragment(w, r, "run", "live", page{Data: d})
}

type reportData struct {
	From, To  string
	Instances []storage.GeneratedInstance
}

// generationReport is the test data creation report over a date range,
// interpreted in the team's timezone; To is inclusive.
func (s *Server) generationReport(w http.ResponseWriter, r *http.Request) {
	repo := sessionFrom(r).repo
	team, err := repo.Settings(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	loc, err := time.LoadLocation(team.Timezone)
	if err != nil {
		loc = time.UTC
	}
	today := time.Now().In(loc)
	from := parseDate(r.URL.Query().Get("from"), loc, today.AddDate(0, 0, -30))
	to := parseDate(r.URL.Query().Get("to"), loc, today)
	if to.Before(from) {
		from, to = to, from
	}
	instances, err := repo.GeneratedInstances(r.Context(), dayStart(from), dayStart(to).AddDate(0, 0, 1))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "report", page{Title: "Test data creation report", Active: "report", Team: team,
		Data: reportData{From: from.Format("2006-01-02"), To: to.Format("2006-01-02"), Instances: instances}})
}

func parseDate(v string, loc *time.Location, fallback time.Time) time.Time {
	if t, err := time.ParseInLocation("2006-01-02", v, loc); err == nil {
		return t
	}
	return fallback
}

func dayStart(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}
