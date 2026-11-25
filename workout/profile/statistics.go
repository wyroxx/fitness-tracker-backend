// Package profile computes calendar-aware statistics without provider calls.
package profile

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"sort"
	"strconv"
	"time"
	_ "time/tzdata" // Production image has no OS timezone database.

	"github.com/VibeTeam/fitness-tracker-backend/workout/models"
	"gorm.io/gorm"
)

type Period struct {
	StartDate string `json:"start_date"`
	EndDate   string `json:"end_date"`
}
type Summary struct {
	WorkoutsCount   int     `json:"workouts_count"`
	SetsCount       int     `json:"sets_count"`
	VolumeKg        float64 `json:"volume_kg"`
	VolumeSetsCount int     `json:"volume_sets_count"`
}
type MuscleItem struct {
	MuscleGroupID uint    `json:"muscle_group_id"`
	Name          string  `json:"name"`
	SetsCount     int     `json:"sets_count"`
	SharePercent  float64 `json:"share_percent"`
	RelativeLoad  float64 `json:"relative_load"`
}
type Distribution struct {
	TotalSets    int          `json:"total_sets"`
	UnmappedSets int          `json:"unmapped_sets"`
	Items        []MuscleItem `json:"items"`
}
type StrengthExercise struct {
	ExerciseID      uint      `json:"exercise_id"`
	Name            string    `json:"name"`
	LastPerformedAt time.Time `json:"last_performed_at"`
}
type Overview struct {
	AsOf                      time.Time          `json:"as_of"`
	Timezone                  string             `json:"timezone"`
	DataRevision              string             `json:"data_revision"`
	Period                    Period             `json:"period"`
	Summary                   Summary            `json:"summary"`
	MuscleDistribution        Distribution       `json:"muscle_distribution"`
	StrengthExercises         []StrengthExercise `json:"strength_exercises"`
	DefaultStrengthExerciseID *uint              `json:"default_strength_exercise_id" extensions:"x-nullable"`
}
type Exercise struct {
	ID   uint   `json:"id"`
	Name string `json:"name"`
}
type Point struct {
	WeekStart       string     `json:"week_start"`
	WeekEnd         string     `json:"week_end"`
	IsPartial       bool       `json:"is_partial"`
	Estimated1RMKg  *float64   `json:"estimated_1rm_kg" extensions:"x-nullable"`
	SourceWorkoutID *string    `json:"source_workout_id" extensions:"x-nullable"`
	SourceSetID     *string    `json:"source_set_id" extensions:"x-nullable"`
	PerformedAt     *time.Time `json:"performed_at" extensions:"x-nullable"`
}
type Change struct {
	Percent       float64 `json:"percent"`
	FromWeekStart string  `json:"from_week_start"`
	ToWeekStart   string  `json:"to_week_start"`
}
type Progress struct {
	AsOf           time.Time `json:"as_of"`
	Timezone       string    `json:"timezone"`
	DataRevision   string    `json:"data_revision"`
	Exercise       Exercise  `json:"exercise"`
	Metric         string    `json:"metric"`
	Unit           string    `json:"unit"`
	FormulaVersion string    `json:"formula_version"`
	Status         string    `json:"status" enums:"ready,insufficient_data,no_data,unsupported"`
	Points         []Point   `json:"points"`
	Change         *Change   `json:"change" extensions:"x-nullable"`
}
type Snapshot struct {
	AsOf      time.Time
	Location  *time.Location
	Revision  string
	Trainings []*models.Training
	Groups    []models.MuscleGroup
	Exercises []models.WorkoutType
}

func Location(name string) (*time.Location, error) {
	if name == "" || name == "Local" {
		return nil, errors.New("invalid timezone")
	}
	return time.LoadLocation(name)
}
func day(t time.Time, loc *time.Location) time.Time {
	t = t.In(loc)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
}
func monday(t time.Time, loc *time.Location) time.Time {
	d := day(t, loc)
	return d.AddDate(0, 0, -(int(d.Weekday())+6)%7)
}
func oneDecimal(n float64) float64 { return math.Round(n*10) / 10 }
func working(s models.WorkoutSet) bool {
	return s.Reps != nil && *s.Reps > 0 && !s.IsWarmup && (s.IsCompleted == nil || *s.IsCompleted)
}
func estimate(s models.WorkoutSet) float64 {
	if !working(s) || s.Weight == nil || *s.Weight <= 0 || *s.Reps > 10 {
		return 0
	}
	if *s.Reps == 1 {
		return *s.Weight
	}
	return *s.Weight * (1 + float64(*s.Reps)/30)
}

// Snapshot uses repeatable read, including preloaded sets, catalog and revision.
func (s *Service) Snapshot(ctx context.Context, uid uint, loc *time.Location) (*Snapshot, error) {
	result := &Snapshot{AsOf: s.Now().UTC(), Location: loc, Revision: "0"}
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var revision models.ProfileRevision
		err := tx.First(&revision, "user_id = ?", uid).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		result.Revision = strconv.FormatUint(revision.Revision, 10)
		if err := tx.Order("id").Find(&result.Groups).Error; err != nil {
			return err
		}
		if err := tx.Order("id").Find(&result.Exercises).Error; err != nil {
			return err
		}
		return tx.Where("user_id = ? AND started_at >= ? AND started_at <= ?", uid, monday(result.AsOf, loc).AddDate(0, 0, -35), result.AsOf).
			Order("started_at, id").Preload("Sessions", "user_id = ?", uid).Preload("Sessions.Sets").Find(&result.Trainings).Error
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return result, err
}
func (s *Snapshot) Overview() Overview { return s.overview(day(s.AsOf, s.Location).AddDate(0, 0, -6)) }
func (s *Snapshot) overview(start time.Time) Overview {
	r := Overview{AsOf: s.AsOf, Timezone: s.Location.String(), DataRevision: s.Revision, Period: Period{start.Format(time.DateOnly), s.AsOf.In(s.Location).Format(time.DateOnly)}, MuscleDistribution: Distribution{Items: []MuscleItem{}}, StrengthExercises: []StrengthExercise{}}
	groups := map[uint]int{}
	for _, g := range s.Groups {
		groups[g.ID] = len(r.MuscleDistribution.Items)
		r.MuscleDistribution.Items = append(r.MuscleDistribution.Items, MuscleItem{MuscleGroupID: g.ID, Name: g.Name})
	}
	catalog := map[uint]models.WorkoutType{}
	for _, e := range s.Exercises {
		catalog[e.ID] = e
	}
	latest := map[uint]time.Time{}
	for _, t := range s.Trainings {
		if t.StartedAt.After(s.AsOf) {
			continue
		}
		inPeriod := !t.StartedAt.Before(start)
		if inPeriod {
			r.Summary.WorkoutsCount++
		}
		for _, session := range t.Sessions {
			e, known := catalog[session.WorkoutTypeID]
			for _, set := range session.Sets {
				if !working(set) {
					continue
				}
				if known && e.SupportsEstimated1RM && estimate(set) > 0 && t.StartedAt.After(latest[e.ID]) {
					latest[e.ID] = t.StartedAt.UTC()
				}
				if !inPeriod {
					continue
				}
				r.Summary.SetsCount++
				// Weight is external load even for weighted bodyweight movements. Never infer body mass.
				if set.Weight != nil && *set.Weight >= 0 {
					r.Summary.VolumeKg += *set.Weight * float64(*set.Reps)
					r.Summary.VolumeSetsCount++
				}
				if idx, ok := groups[e.MuscleGroupID]; known && ok {
					r.MuscleDistribution.Items[idx].SetsCount++
				} else {
					r.MuscleDistribution.UnmappedSets++
				}
			}
		}
	}
	maxSets := 0
	for _, g := range r.MuscleDistribution.Items {
		if g.SetsCount > maxSets {
			maxSets = g.SetsCount
		}
	}
	for i := range r.MuscleDistribution.Items {
		g := &r.MuscleDistribution.Items[i]
		if r.Summary.SetsCount > 0 {
			g.SharePercent = oneDecimal(100 * float64(g.SetsCount) / float64(r.Summary.SetsCount))
		}
		if maxSets > 0 {
			g.RelativeLoad = float64(g.SetsCount) / float64(maxSets)
		}
	}
	r.MuscleDistribution.TotalSets = r.Summary.SetsCount
	r.Summary.VolumeKg = oneDecimal(r.Summary.VolumeKg)
	for id, at := range latest {
		r.StrengthExercises = append(r.StrengthExercises, StrengthExercise{id, catalog[id].Name, at})
	}
	sort.Slice(r.StrengthExercises, func(i, j int) bool {
		a, b := r.StrengthExercises[i], r.StrengthExercises[j]
		if a.LastPerformedAt.Equal(b.LastPerformedAt) {
			return a.ExerciseID < b.ExerciseID
		}
		return a.LastPerformedAt.After(b.LastPerformedAt)
	})
	if len(r.StrengthExercises) > 0 {
		id := r.StrengthExercises[0].ExerciseID
		r.DefaultStrengthExerciseID = &id
	}
	return r
}
func (s *Snapshot) Progress(id uint) (Progress, error) {
	var exercise *models.WorkoutType
	for i := range s.Exercises {
		if s.Exercises[i].ID == id {
			exercise = &s.Exercises[i]
			break
		}
	}
	if exercise == nil {
		return Progress{}, gorm.ErrRecordNotFound
	}
	r := Progress{AsOf: s.AsOf, Timezone: s.Location.String(), DataRevision: s.Revision, Exercise: Exercise{id, exercise.Name}, Metric: "estimated_1rm", Unit: "kg", FormulaVersion: "epley_v1", Status: "no_data", Points: make([]Point, 6)}
	start := monday(s.AsOf, s.Location).AddDate(0, 0, -35)
	indices := map[string]int{}
	for i := range r.Points {
		week := start.AddDate(0, 0, 7*i)
		r.Points[i] = Point{WeekStart: week.Format(time.DateOnly), WeekEnd: week.AddDate(0, 0, 6).Format(time.DateOnly), IsPartial: i == 5}
		indices[r.Points[i].WeekStart] = i
	}
	if !exercise.SupportsEstimated1RM {
		r.Status = "unsupported"
		return r, nil
	}
	raw := [6]float64{}
	bestIDs := [6]uint{}
	for _, t := range s.Trainings {
		if t.StartedAt.After(s.AsOf) {
			continue
		}
		idx, ok := indices[monday(t.StartedAt, s.Location).Format(time.DateOnly)]
		if !ok {
			continue
		}
		for _, session := range t.Sessions {
			if session.WorkoutTypeID != id {
				continue
			}
			for _, set := range session.Sets {
				value := estimate(set)
				if value == 0 {
					continue
				}
				p := &r.Points[idx]
				better := value > raw[idx] || value == raw[idx] && (p.PerformedAt == nil || t.StartedAt.After(*p.PerformedAt) || t.StartedAt.Equal(*p.PerformedAt) && set.ID < bestIDs[idx])
				if better {
					raw[idx] = value
					bestIDs[idx] = set.ID
					workoutID, setID := strconv.FormatUint(uint64(t.ID), 10), strconv.FormatUint(uint64(set.ID), 10)
					at := t.StartedAt.UTC()
					v := oneDecimal(value)
					p.Estimated1RMKg = &v
					p.SourceWorkoutID = &workoutID
					p.SourceSetID = &setID
					p.PerformedAt = &at
				}
			}
		}
	}
	first, last, count := -1, -1, 0
	for i, v := range raw {
		if v > 0 {
			if first < 0 {
				first = i
			}
			last = i
			count++
		}
	}
	if count == 1 {
		r.Status = "insufficient_data"
	}
	if count >= 2 {
		r.Status = "ready"
		r.Change = &Change{oneDecimal((raw[last]/raw[first] - 1) * 100), r.Points[first].WeekStart, r.Points[last].WeekStart}
	}
	return r, nil
}
