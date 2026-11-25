## How to run
### With docker compose
Copy `.env.example` to `.env` and fill in `ACCESS_SECRET` and `REFRESH_SECRET`.
Generate each secret separately with `openssl rand -hex 32`.

```bash
docker compose up
```
### Locally
- Set up PostgreSQL locally or run it from docker compose, and set `GROQ_API_KEY` for workout suggestions
- Export `ACCESS_SECRET` and `REFRESH_SECRET` in the server environment (a local `.env` is not loaded automatically by Go).
- Run `go run .`

The server refuses to start when either JWT secret is missing, blank, or uses one of the old published defaults. Keep secrets stable across restarts. Replacing existing secrets invalidates tokens signed with those secrets.

On SIGINT/SIGTERM the API stops accepting new connections and waits up to 35 seconds
for active HTTP requests (the 30-second AI timeout plus a 5-second margin). If that
deadline expires, remaining connections are closed. The background insight worker
is cancelled and joined before the process exits. Docker Compose allows 45 seconds
before SIGKILL (`stop_grace_period`).

## API Documentation
- Swagger available in `./docs/`
- Or by `/swagger/index.html` endpoint


## Database schema

The server does not run migrations on startup. Provision the database schema separately before starting the API.

## Profile API

All routes require a Bearer access token. The Profile contract uses snake_case,
UTC timestamps and an explicit IANA `timezone` for calendar statistics. Unknown
or missing timezones return 422. One `Training` is one workout; its stored
`WorkoutSession` rows are exercises, not additional workouts. The existing Swift
creation envelope (`sessions` containing exactly one Workout) is unchanged.

Apply [migrations/001_profile_update.sql](migrations/001_profile_update.sql), then
[migrations/002_remove_training_status.sql](migrations/002_remove_training_status.sql)
to the existing PostgreSQL schema before deploying. If 001 was already applied,
apply only 002. Startup deliberately does not run migrations. All saved trainings
are completed; there is no training status field. Migration 002 preserves existing
trainings and invalidates statistics for any previously excluded records.
Nullable set-level `is_completed` means
positive reps count as completed, and `is_warmup` defaults to false. `weight`
now accepts fractional kilograms; missing weight remains unknown. Existing
integer payloads and response numbers are preserved. Weight must be between 0 and
500 kg, and reps must be an integer between 0 and 100 per set; both remain
optional. POST/PUT reject values outside these bounds with 400 before writing.
If older or externally imported data produces non-finite statistics, profile
endpoints return a JSON `500 INVALID_STATISTICS` error instead of an empty 200.
Such data must be corrected; it is not silently clipped or sent to the AI provider.

Review the exercise catalog after migration: `load_type` is one of `external`,
`bodyweight`, `assisted`, `other`. Explicitly opt eligible
exercises into estimated 1RM using `supports_estimated_1rm`. Migration defaults
this flag to false rather than
inventing exercise capabilities. Each exercise has one primary muscle group.

- `GET /profile/overview?timezone=Europe%2FMoscow`: today and six preceding local
  calendar days through `as_of`. Includes summary, all catalog muscle groups
  (including zeros), eligible exercises from six weeks and the default selection.
- `GET /profile/strength-progress?exercise_id=12&timezone=Europe%2FMoscow`: exactly
  six Monday-based calendar weeks, oldest first; current week is partial.
  Returns `ready`, `insufficient_data`, `no_data` or `unsupported`. Unknown
  exercise IDs return 404. Missing weeks contain null values and null sources.
- `GET /profile/coach/insight?timezone=Europe%2FMoscow&locale=en`: asynchronous
  recommendation; states are `pending`, `ready`, `insufficient_data`, `unavailable`.
  Poll after `retry_after_seconds`. No completed working sets in six weeks means
  insufficient data. Evidence is built by the server from its statistics.
- `POST /profile/coach/messages`: `{ "question": "How can I improve my bench press?",
  "timezone": "Europe/Moscow", "locale": "en" }`. Returns `200` with
  `{ "answer": "...", "data_revision": "184" }` in the same HTTP request.
  Each question is independent: no history, conversation ID, background question
  generation or result polling. Prompts and answers are not saved. Trimmed questions
  must contain 1–2000 Unicode characters. For existing clients, omitted timezone
  defaults to `UTC`, omitted locale to `en`, and omitted question (`{}`) requests an
  automatic overview. Explicit blank questions and invalid supplied parameters
  return 422. The provider call is bounded by a 30-second service timeout (the
  current HTTP provider client also has its own 15-second timeout) and is cancelled
  when the HTTP request is cancelled. Provider errors/timeouts return retryable 503.
- `PUT /trainings/{id}`: replace an owned training using the creation envelope.
  Every saved training is completed. Sets accept optional `is_completed` and
  `is_warmup`. Replacement recreates nested sets;
  returned source IDs identify the persisted version. Training ID is preserved.

All saved trainings count; counted sets must be completed working sets with
positive reps. Warmups, deleted trainings and future starts are excluded. Set performance
is attributed to the training's `started_at` (the current input has no separate
set timestamps). Volume sums known nonnegative external weights times reps;
known zero participates in `volume_sets_count`, missing weight does not. Body mass
is never inferred. Unmapped sets remain in the distribution denominator.
`relative_load` is each group's set count divided by the largest group count.

Estimated 1RM (`epley_v1`) uses actual weight for 1 rep, `weight * (1 + reps / 30)`
for 2–10 reps, positive weights only and explicit exercise eligibility. The weekly
maximum wins; ties prefer a later training then the lower numeric set ID. Change
compares the earliest and latest populated weeks using unrounded values. Values
and percentages are rounded to one decimal at output; relative load remains a
ratio. Fewer than two populated weeks gives null change. Default exercise is the
most recently performed eligible exercise, then the lowest ID.

Training create/update/delete and revision increment are transactional. Statistics
are read in one repeatable-read snapshot without an aggregate cache, so the next
GET reflects a successful mutation. AI cache keys include user, revision, local
date, timezone, locale, algorithm version and catalog metadata. Existing insight
jobs become stale on mutation. New keys return pending while regeneration runs;
stale text is not reused for a different key. Day/week rollover needs no write.

The database-backed worker handles only automatic insights. It claims expiring
leases and resumes pending insight jobs after restarts. Multiple API instances
can safely claim jobs; a crash can repeat an upstream call after lease expiry,
but only one insight is published. Questions are answered synchronously using
computed six-week statistics, excluding account identifiers, email and workout
titles. Previous prompts and answers are never sent as context. Provider failures
never block overview/progress and never expose internal error text.

Set `GROQ_API_KEY` for AI, `COACH_REQUESTS_PER_WINDOW` (default 20) and
`COACH_RATE_WINDOW` (default `1h`) for shared per-user generation limits. Insight
jobs, insight retries and synchronous questions consume quota; cached insights
and polling do not. Each repeated question is a new generation and consumes quota.
429 responses include `Retry-After`. Failed insights can be retried after 60 seconds.
For synchronous questions, only technical quota metadata is stored in `coach_jobs`
(`kind=rate_limit`), with no prompt, context or response text. There is no message
history table or `/coach/messages` / `/coach/requests/{request_id}` API.
The legacy `/profile/stats` and `/suggest-workout` remain available. Overview and
strength-progress use the new contract and require timezone.

Swagger 2.0 (OpenAPI) is served at `/swagger/index.html`; generated JSON/YAML live
in `docs/`. [docs/profile-examples.json](docs/profile-examples.json) illustrates
all response states. Regenerate the contract with:

```sh
go run github.com/swaggo/swag/cmd/swag init --parseDependencyLevel 3 --parseInternal --exclude workout,user,shared,llm
```

### Demo account and validation

On a development/test database with the migration applied, set `DATABASE_URL`,
`PROFILE_DEMO_EMAIL` (a new email) and `PROFILE_DEMO_PASSWORD` (12+ characters), then:

```sh
go run ./cmd/profile-fixture
```

This creates a separate account, an explicitly eligible demo exercise and six
weeks of data atomically. It refuses an existing email. Sign in through the normal
auth endpoint; no demo passwords or tokens are embedded in the repository.

Run each Go module's tests (the root module does not recurse into nested modules):

```sh
go test ./...
(cd workout && go test -race ./...)
(cd shared && go test ./...)
(cd user && go test ./...)
(cd llm && go test ./...)
```

Tests use isolated SQLite databases and fake AI providers; they cover calendar/DST
boundaries, empty weeks, fractional weight, exclusions, ties, mutation invalidation,
user isolation, independent synchronous questions, cancellation, timeouts, insight
worker recovery, rate limits and provider failures.
