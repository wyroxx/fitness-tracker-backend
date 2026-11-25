-- Apply once to the existing PostgreSQL schema before deploying this version.
BEGIN;
ALTER TABLE trainings ADD COLUMN status text NOT NULL DEFAULT 'completed';
ALTER TABLE trainings ADD CONSTRAINT trainings_status_check CHECK (status IN ('completed', 'draft'));
ALTER TABLE workout_sets ALTER COLUMN weight TYPE double precision USING weight::double precision;
ALTER TABLE workout_sets ADD COLUMN is_completed boolean;
ALTER TABLE workout_sets ADD COLUMN is_warmup boolean NOT NULL DEFAULT false;
ALTER TABLE workout_types ADD COLUMN load_type text NOT NULL DEFAULT 'external';
ALTER TABLE workout_types ADD CONSTRAINT workout_types_load_type_check CHECK (load_type IN ('external', 'bodyweight', 'assisted', 'other'));
-- Explicit opt-in only. Review your exercise catalog; do not enable all exercises blindly.
ALTER TABLE workout_types ADD COLUMN supports_estimated_1rm boolean NOT NULL DEFAULT false;

CREATE TABLE profile_revisions (
 user_id bigint PRIMARY KEY,
 revision bigint NOT NULL DEFAULT 0
);
INSERT INTO profile_revisions (user_id, revision) SELECT DISTINCT user_id, 1 FROM trainings;
CREATE TABLE coach_jobs (
 id varchar(64) PRIMARY KEY,
 user_id bigint NOT NULL,
 kind text NOT NULL CHECK (kind IN ('insight', 'rate_limit')),
 cache_key text UNIQUE,
 status text NOT NULL CHECK (status IN ('pending', 'completed', 'failed')),
 timezone text,
 locale text,
 data_revision text,
 context_json text,
 text text,
 evidence_json text,
 error_code text,
 is_stale boolean NOT NULL DEFAULT false,
 lease_token text,
 lease_until timestamptz,
 created_at timestamptz NOT NULL,
 updated_at timestamptz,
 generated_at timestamptz
);
CREATE INDEX coach_jobs_pending ON coach_jobs(status, lease_until, created_at);
CREATE INDEX coach_jobs_user_created ON coach_jobs(user_id, created_at);
COMMIT;
