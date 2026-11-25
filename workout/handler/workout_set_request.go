package handler

import "github.com/VibeTeam/fitness-tracker-backend/workout/models"

type workoutSetRequest struct {
	IsCompleted *bool    `json:"is_completed"`
	IsWarmup    bool     `json:"is_warmup"`
	SetNumber   int      `json:"set_number" binding:"gte=0" example:"1"`
	Weight      *float64 `json:"weight" binding:"omitempty,gte=0,lte=500" minimum:"0" maximum:"500" example:"50"` // External load in kilograms; omit for bodyweight exercises.
	Reps        *int     `json:"reps" binding:"omitempty,gte=0,lte=100" minimum:"0" maximum:"100" example:"10"`
}

func workoutSetModels(reqs []workoutSetRequest) []models.WorkoutSet {
	sets := make([]models.WorkoutSet, len(reqs))
	for i, req := range reqs {
		setNumber := req.SetNumber
		if setNumber == 0 {
			setNumber = i + 1
		}
		sets[i] = models.WorkoutSet{
			SetNumber:   setNumber,
			IsCompleted: req.IsCompleted, IsWarmup: req.IsWarmup,
			Weight: req.Weight,
			Reps:   req.Reps,
		}
	}
	return sets
}
