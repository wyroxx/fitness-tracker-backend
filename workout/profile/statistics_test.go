package profile

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/VibeTeam/fitness-tracker-backend/workout/models"
	"github.com/stretchr/testify/require"
)

func p[T any](v T) *T { return &v }
func instant(raw string) time.Time {
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		panic(err)
	}
	return t
}
func fixtureSnapshot(now string, zone string) *Snapshot {
	loc, err := Location(zone)
	if err != nil {
		panic(err)
	}
	return &Snapshot{AsOf: instant(now), Location: loc, Revision: "7", Groups: []models.MuscleGroup{{ID: 1, Name: "Chest"}, {ID: 2, Name: "Back"}}, Exercises: []models.WorkoutType{{ID: 1, Name: "Bench", MuscleGroupID: 1, SupportsEstimated1RM: true}, {ID: 2, Name: "Pull up", MuscleGroupID: 2, LoadType: "bodyweight"}, {ID: 3, Name: "Unmapped", SupportsEstimated1RM: true}}}
}
func training(id uint, at string, exercise uint, sets ...models.WorkoutSet) *models.Training {
	return &models.Training{ID: id, UserID: 1, StartedAt: instant(at), Sessions: []models.WorkoutSession{{WorkoutTypeID: exercise, Sets: sets}}}
}
func TestLocalCalendarBoundariesAndDST(t *testing.T) {
	s := fixtureSnapshot("2026-11-23T00:30:00Z", "Europe/Moscow")
	s.Trainings = []*models.Training{
		training(1, "2026-11-16T20:59:59Z", 1, models.WorkoutSet{Reps: p(10)}),
		training(2, "2026-11-16T21:00:00Z", 1, models.WorkoutSet{Reps: p(10)}),
		training(3, "2026-11-23T00:30:00Z", 1, models.WorkoutSet{Reps: p(10)}),
		training(4, "2026-11-23T00:30:01Z", 1, models.WorkoutSet{Reps: p(10)}),
	}
	require.Equal(t, 2, s.Overview().Summary.WorkoutsCount)
	s.Location, _ = Location("UTC")
	require.Equal(t, 1, s.Overview().Summary.WorkoutsCount)
	loc, _ := Location("America/New_York")
	now := instant("2026-11-02T05:30:00Z")
	start := day(now, loc).AddDate(0, 0, -6)
	require.Equal(t, "2026-10-27T04:00:00Z", start.UTC().Format(time.RFC3339))
	require.Equal(t, "2026-11-02", monday(now, loc).Format(time.DateOnly))
	// Calendar arithmetic crosses a 25-hour day without shifting midnight.
	require.Equal(t, 145*time.Hour, day(now, loc).Sub(start))
}
func TestWorkingSetsMappingAndUnknownWeight(t *testing.T) {
	s := fixtureSnapshot("2026-11-23T17:00:00Z", "UTC")
	s.Trainings = []*models.Training{
		training(1, "2026-11-23T12:00:00Z", 1, models.WorkoutSet{Weight: p(52.5), Reps: p(10)}, models.WorkoutSet{Weight: p(0.0), Reps: p(5)}, models.WorkoutSet{Weight: p(900.0), Reps: p(5), IsWarmup: true}, models.WorkoutSet{Reps: p(5), IsCompleted: p(false)}, models.WorkoutSet{Reps: p(0)}),
		training(2, "2026-11-23T13:00:00Z", 2, models.WorkoutSet{Reps: p(8)}),
		training(3, "2026-11-23T14:00:00Z", 3, models.WorkoutSet{Reps: p(8)}),
		training(4, "2026-11-23T14:00:00Z", 1, models.WorkoutSet{Weight: p(60.0), Reps: p(10)}),
	}
	r := s.Overview()
	require.Equal(t, Summary{WorkoutsCount: 4, SetsCount: 5, VolumeKg: 1125, VolumeSetsCount: 3}, r.Summary)
	require.Equal(t, 1, r.MuscleDistribution.UnmappedSets)
	require.Equal(t, 60.0, r.MuscleDistribution.Items[0].SharePercent)
	require.InDelta(t, 1.0/3, r.MuscleDistribution.Items[1].RelativeLoad, 0.000001)
	require.Len(t, r.StrengthExercises, 1)
	require.Equal(t, uint(1), *r.DefaultStrengthExerciseID)
}
func TestProgressFormulaTiesNullsAndStatuses(t *testing.T) {
	s := fixtureSnapshot("2026-11-23T17:00:00Z", "UTC")
	r, err := s.Progress(1)
	require.NoError(t, err)
	require.Equal(t, "no_data", r.Status)
	require.Len(t, r.Points, 6)
	require.Nil(t, r.Change)
	require.True(t, r.Points[5].IsPartial)
	r, err = s.Progress(2)
	require.NoError(t, err)
	require.Equal(t, "unsupported", r.Status)
	require.Len(t, r.Points, 6)
	_, err = s.Progress(999)
	require.Error(t, err)
	s.Trainings = []*models.Training{
		training(1, "2026-10-19T12:00:00Z", 1, models.WorkoutSet{ID: 1, Weight: p(60.01), Reps: p(1)}, models.WorkoutSet{ID: 2, Weight: p(999.0), Reps: p(11)}),
		training(2, "2026-11-22T12:00:00Z", 1, models.WorkoutSet{ID: 3, Weight: p(60.04), Reps: p(2)}),
		training(3, "2026-11-22T13:00:00Z", 1, models.WorkoutSet{ID: 8, Weight: p(60.04), Reps: p(2)}, models.WorkoutSet{ID: 7, Weight: p(60.04), Reps: p(2)}),
	}
	r, err = s.Progress(1)
	require.NoError(t, err)
	require.Equal(t, "ready", r.Status)
	require.Equal(t, "3", *r.Points[4].SourceWorkoutID)
	require.Equal(t, "7", *r.Points[4].SourceSetID)
	require.Nil(t, r.Points[5].Estimated1RMKg)
	require.Equal(t, 6.7, r.Change.Percent)
	require.Equal(t, "2026-11-16", r.Change.ToWeekStart)
	// Earlier training and later session ordering must not affect deterministic ties.
	s.Trainings[1], s.Trainings[2] = s.Trainings[2], s.Trainings[1]
	again, _ := s.Progress(1)
	require.Equal(t, r, again)
	s.Trainings = s.Trainings[:1]
	r, _ = s.Progress(1)
	require.Equal(t, "insufficient_data", r.Status)
	require.Nil(t, r.Change)
}
func TestDefaultExerciseLatestThenLowestID(t *testing.T) {
	s := fixtureSnapshot("2026-11-23T17:00:00Z", "UTC")
	s.Trainings = []*models.Training{
		training(1, "2026-11-23T12:00:00Z", 3, models.WorkoutSet{Weight: p(30.0), Reps: p(1)}), training(2, "2026-11-23T12:00:00Z", 1, models.WorkoutSet{Weight: p(30.0), Reps: p(1)}),
	}
	require.Equal(t, uint(1), *s.Overview().DefaultStrengthExerciseID)
	s.Trainings[0].StartedAt = s.Trainings[0].StartedAt.Add(time.Minute)
	require.Equal(t, uint(3), *s.Overview().DefaultStrengthExerciseID)
}

func TestCoachContextPreservesProgressAcrossMissingWeeks(t *testing.T) {
	s := fixtureSnapshot("2026-11-23T17:00:00Z", "UTC")
	s.Trainings = []*models.Training{
		training(1, "2026-10-19T12:00:00Z", 1, models.WorkoutSet{Weight: p(80.0), Reps: p(1)}),
		training(2, "2026-11-23T12:00:00Z", 1, models.WorkoutSet{Weight: p(90.0), Reps: p(1)}),
	}
	raw, evidence, err := s.coachContext("en")
	require.NoError(t, err)
	var context struct {
		Weekly   coachPeriod     `json:"last_seven_days"`
		SixWeeks coachPeriod     `json:"six_weeks"`
		Progress []coachProgress `json:"strength_progress"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &context))
	require.Equal(t, 1, context.Weekly.DirectSets["Chest"])
	require.Equal(t, 2, context.SixWeeks.DirectSets["Chest"])
	require.Equal(t, 1, evidence[0].Value)
	require.Len(t, context.Progress, 1)
	require.Equal(t, "Bench", context.Progress[0].Exercise)
	require.Equal(t, map[string]float64{"2026-10-19": 80, "2026-11-23": 90}, context.Progress[0].ByWeek)
	require.Equal(t, &Change{12.5, "2026-10-19", "2026-11-23"}, context.Progress[0].Change)
}
