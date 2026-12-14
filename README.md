# TDMS

Test Data Management System — implements the design in
`Test Data Management System (TDMS) — Requirements & Design.md`. It
self-heals airline test data: it reads the requirement + validity block QA
write on each QMetry test case, keeps a live PNR matching it, and retires and
regenerates the PNR whenever the live check finds it unusable. Many teams
share one TDMS through a web UI, each seeing only its own data.

## How a run works

Every run — scheduled, a custom scan, or an action on selected test cases —
has two steps:

1. **Sync** — list the team's test cases in its QMetry folder (one search
   call returns every TDMS block) and store each block per environment. Test
   cases without a block are ignored; a test case that leaves the folder is
   *orphaned* (only after a complete, non-empty listing of the whole folder).
   A sync failure is recorded but doesn't stop step 2.
2. **Evaluate** — check each slot's live PNR against its **stored** block,
   then act by mode:
   - `check` — report only.
   - `heal` — retire invalid PNRs and generate fresh ones; fill empty slots.
   - `regenerate` — replace the PNRs of selected test cases even if valid.

A PNR is retired only on a positive finding, with a reason kept in its trail:

| Finding | Retire reason |
| --- | --- |
| `checkin_window` closed (now past departure − `closes_hrs`) | `expired` |
| `booking_status` failed and equals the rule's `consumed_when` | `consumed` |
| `booking_status` failed otherwise, or PSS returns 404 | `dead` |
| The test case's block changed since generation | `requirement_changed` |
| Regenerated from the UI | `manual` |

If PSS can't be reached or the data can't be evaluated, the outcome is
`check_error` and the PNR is left alone.

## Multi-team model

- **Isolation key:** `team_id`. Every table carries it or reaches it
  through `slots`; the web layer only ever gets a repo bound to the signed-in
  user's team, and another team's IDs answer 404.
- **Operator** (whoever runs the server) creates teams, assigns each team's
  QMetry project, and defines environments and their PSS URLs — from the CLI.
- **Team admins** configure the folder path, custom field, environments
  (from the operator's list), daily run times + timezone, report email
  recipients, and members.
- **Members** run scans, validate / heal / regenerate selected test cases,
  and read reports.
- One shared QMetry service account; its credentials stay in `.env`.

## Running it

```bash
cp .env.example .env    # QMETRY_*, DATABASE_URL, optional SMTP_* — see comments inside
go build -o tdms ./cmd/tdms

# Operator setup (once):
./tdms add-environment --name acp-dev --pss-url https://rag-chatbot-project-1.onrender.com
./tdms create-team --name booking-squad --project ACP --env acp-dev \
    --admin-email you@example.com --field qcf_7932330 --folder /chatbot-booking-retrival
#   → prints the admin's temporary password (changed at first sign-in)

./tdms serve            # UI on :8080, plus the worker and scheduler
```

Migrations apply automatically on start, into a dedicated `tdms` Postgres
schema. `DATABASE_URL` is either the local `docker compose up -d` Postgres or
a Supabase **Session pooler** URI (not the REST `SUPABASE_URL` the PSS uses;
the `tdms` schema keeps TDMS off Supabase's public Data API).

`./tdms scan --team booking-squad --mode check|heal` runs one scan
synchronously and prints the report — handy for testing without the UI.

## UI

| Page | For |
| --- | --- |
| Dashboard | Slot counts per environment, next scheduled run, recent runs and problems |
| Test cases | Every test case in the folder (mirrored from QMetry, with or without a TDMS block): folder tree, search by key or summary, filters, 5/10/20/50/100 rows per page (remembered), test data (PNR + last name) per environment. Expand a row for its raw YAML block and PNR history. Select rows → Validate / Heal / Regenerate |
| Author | The AI authoring tool: pick a synced test case (its description, precondition and steps are fetched from QMetry) or paste one; the AI proposes its test data, QA edits the form, and **Generate YAML** renders the block to copy into the test case. See below |
| Custom scan | Folder- or environment-wide scan, report-only or heal |
| Runs | History, and a live-updating report per run with its **activity log**: every sync step, PSS check with rule-by-rule results, retirement and generation step. Filter by level, search, page, and download as `.txt`. Logs are kept `TDMS_LOG_RETENTION_DAYS` (default 30) |
| Creation report | Every PNR created in a date range, and what became of it |
| Settings (admin) | Integration + Test connection, environments, run times, report emails |
| Members (admin) | Add, reset, change role, remove |

Security: bcrypt passwords with forced change of temporary ones, hashed
server-side session tokens (12h absolute / 2h idle, HttpOnly + Secure +
SameSite=Lax cookies), per-IP and per-email login rate limiting, Go 1.25's
cross-origin protection against CSRF, and a strict Content-Security-Policy.

## Layout

| Path | What it does |
| --- | --- |
| `cmd/tdms` | CLI: `serve`, `add-environment`, `create-team`, `scan` |
| `internal/web` | Handlers, embedded templates, vendored htmx |
| `internal/auth` | Password hashing, temp passwords, session tokens |
| `internal/worker` | Runs queued runs one at a time; emails reports |
| `internal/scheduler` | Queues each team's daily heal runs in its timezone |
| `internal/scan` | The sync + evaluate pipeline, retire reasons, the `Source` interface for test management apps |
| `internal/notify` | SMTP report emails, one per recipient per run |
| `internal/storage`, `migrations/` | Postgres: global `Store` (operator, worker, login) and team-scoped `TeamRepo` |
| `internal/qmetry` | QMetry client: project/folder resolution, test-case search, block parsing |
| `internal/pss` | PSS client: booking lookup (404 → `ErrNotFound`) and generation calls |
| `internal/generate` | Requirement → live PNR |
| `internal/dictionary`, `internal/rules` | Rule and requirement vocabulary, requirement validation, and the generic evaluator |
| `internal/authoring`, `internal/llm` | The AI authoring tool (extraction with evidence checks, form ↔ block, canonical YAML) and the pluggable LLM providers |
| `internal/ingest`, `internal/reldate`, `internal/model` | Block hashing, `T+90d` dates, shared types |

## Not done yet

- **Ancillaries.** Generation fails loudly if a requirement declares a
  seat/baggage/lounge other than `none` — that mapping isn't designed yet.
- **Reservation** (handing a PNR to a test run under a lock) — the schema has
  the columns; nothing uses them yet.
- **SHARED data across tests.** Each test case still gets its own slot; the
  design doc's many-tests-share-one-PNR dedup isn't built.
- **Writing the block back to QMetry.** The authoring tool is copy-paste only.

**Block schema notes** (not yet reflected in the design doc):
- `requirement.return` (relative date, like `depart`) is required when
  `trip_type: round_trip`.
- `booking.status` accepts PSS's full status set (`HELD`, `CONFIRMED`,
  `TICKETED`, `CHECKED_IN`, `BOARDED`, `FLOWN`, `CANCELLED`, `REFUNDED`).
  Cancelling a *ticketed* booking in PSS yields `REFUNDED`, so a cancel test
  on a ticketed PNR should declare `consumed_when: REFUNDED`.

## The AI authoring tool

The design doc's rule is that the AI never writes the block. Here it only
proposes values, and code decides what to use:

1. **Closed vocabulary.** The LLM answers through its provider's
   structured-output feature, with a JSON Schema generated from the
   dictionary (`internal/dictionary`, v1.2.0): airlines, trip types,
   cabins, passenger types and booking statuses are enums, and rules are a
   fixed-shape object per template.
2. **Every value needs a quote.** Each proposed value comes with a
   verbatim quote from the test case. Code checks the quote is really
   there (ignoring case and punctuation) and **drops any value whose quote
   isn't**. The field then falls back to a default, and the form says why.
3. **Code re-checks everything.** The answer is decoded strictly (unknown
   fields rejected) and every enum is checked again, since local models
   enforce schemas loosely. Dates come back as numbers and code writes
   `T+90d`.
4. **Provenance badges.** Each field shows where its value came from:
   *From test case* (with the quote), *Interpreted* (the quote is real but
   the value is a reading of it, e.g. "next month" → 30 days, or "Abu Dhabi"
   → AUH), *Default*, *Needs input*, or *Edited*.
5. **Generate** validates the form (`dictionary.ValidateRequirement`, the
   same check generation runs, plus `Compile` on every rule, plus checks
   for blocks that are legal but unusable, such as a status rule a freshly
   generated PNR would fail). It then renders the canonical YAML and
   re-reads it through `qmetry.ParseBlock` and `Compile`, requiring the
   same block hash. It also shows a plain-English read-back to confirm,
   mis-declaration warnings (e.g. SHARED plus `consumed_when`), and whether
   pasting it changes the test case's current block. A change means new
   PNRs on the next scan.

Providers: `openai` (and anything OpenAI-compatible), `azure`, `anthropic`,
`gemini` and `ollama`. Set them with `LLM_*` in `.env` (see `.env.example`).
Without an LLM the page is a manual form with the same validation.

## Local dev setup

Go isn't installed system-wide on this machine; a local toolchain lives at
`~/.local/go` (run `export PATH="$HOME/.local/go/bin:$PATH"`).
`go test ./...` runs the unit tests (no database needed).
