-- The PostgreSQL image runs this only when it initializes a new data directory.
BEGIN;

CREATE TABLE users (
    id bigserial PRIMARY KEY,
    name text NOT NULL,
    email text NOT NULL UNIQUE,
    password_hash text NOT NULL,
    created_at timestamptz
);

CREATE TABLE muscle_groups (
    id bigserial PRIMARY KEY,
    name text NOT NULL
);

CREATE TABLE workout_types (
    id bigserial PRIMARY KEY,
    name text NOT NULL,
    muscle_group_id bigint NOT NULL REFERENCES muscle_groups(id),
    description text
);
CREATE INDEX idx_workout_types_muscle_group_id ON workout_types(muscle_group_id);

CREATE TABLE trainings (
    id bigserial PRIMARY KEY,
    user_id bigint NOT NULL REFERENCES users(id),
    title text NOT NULL,
    started_at timestamptz NOT NULL,
    created_at timestamptz,
    updated_at timestamptz
);
CREATE INDEX idx_trainings_user_id ON trainings(user_id);
CREATE INDEX idx_trainings_started_at ON trainings(started_at);

CREATE TABLE workout_sessions (
    id bigserial PRIMARY KEY,
    training_id bigint REFERENCES trainings(id) ON DELETE CASCADE,
    workout_type_id bigint NOT NULL REFERENCES workout_types(id),
    user_id bigint NOT NULL REFERENCES users(id),
    order_index bigint NOT NULL DEFAULT 0,
    datetime timestamptz NOT NULL
);
CREATE INDEX idx_workout_sessions_training_id ON workout_sessions(training_id);
CREATE INDEX idx_workout_sessions_user_id ON workout_sessions(user_id);
CREATE INDEX idx_workout_sessions_workout_type_id ON workout_sessions(workout_type_id);

CREATE TABLE workout_sets (
    id bigserial PRIMARY KEY,
    workout_session_id bigint NOT NULL REFERENCES workout_sessions(id) ON DELETE CASCADE,
    set_number bigint NOT NULL,
    weight bigint,
    reps bigint
);
CREATE INDEX idx_workout_sets_workout_session_id ON workout_sets(workout_session_id);

COMMIT;

\i /migrations/001_profile_update.sql
\i /migrations/002_remove_training_status.sql
