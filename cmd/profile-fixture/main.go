// profile-fixture creates an isolated demo account and six weeks of training.
// Run only against a development/test database with the profile migration applied.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	usermodels "github.com/VibeTeam/fitness-tracker-backend/user/models"
	"github.com/VibeTeam/fitness-tracker-backend/workout/models"
	"github.com/VibeTeam/fitness-tracker-backend/workout/repository/gormrepository"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func main() {
	databaseURL, email, password := os.Getenv("DATABASE_URL"), os.Getenv("PROFILE_DEMO_EMAIL"), os.Getenv("PROFILE_DEMO_PASSWORD")
	if databaseURL == "" || email == "" || len(password) < 12 {
		log.Fatal("Set DATABASE_URL, PROFILE_DEMO_EMAIL and PROFILE_DEMO_PASSWORD (at least 12 characters); use a test database")
	}
	db, err := gorm.Open(postgres.Open(databaseURL), &gorm.Config{})
	if err != nil {
		log.Fatal("Could not connect to test database")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		log.Fatal("Could not hash demo password")
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		// Unique email prevents overwriting an existing account or silently duplicating history.
		user := usermodels.User{Name: "Profile Demo", Email: email, PasswordHash: string(hash)}
		if err := tx.Create(&user).Error; err != nil {
			return err
		}
		group := models.MuscleGroup{Name: "Profile Demo Chest"}
		if err := tx.Create(&group).Error; err != nil {
			return err
		}
		exercise := models.WorkoutType{Name: "Profile Demo Bench Press", MuscleGroupID: group.ID, LoadType: "external", SupportsEstimated1RM: true}
		if err := tx.Create(&exercise).Error; err != nil {
			return err
		}
		now := time.Now().UTC()
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		monday := today.AddDate(0, 0, -(int(today.Weekday())+6)%7)
		repo := gormrepository.NewTrainingRepository(tx)
		for week := 0; week < 6; week++ {
			at := monday.AddDate(0, 0, -35+week*7)
			weight, reps := 50.0+float64(week)*2.5, 8
			training := models.Training{UserID: user.ID, Title: "Profile demo", StartedAt: at, Sessions: []models.WorkoutSession{{UserID: user.ID, WorkoutTypeID: exercise.ID, Datetime: at, Sets: []models.WorkoutSet{{SetNumber: 1, Weight: &weight, Reps: &reps}, {SetNumber: 2, Weight: &weight, Reps: &reps}}}}}
			if err := repo.Create(context.Background(), &training); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		log.Fatal("Could not create fixture; check migrations and use a new demo email")
	}
	fmt.Println("Demo account created with six weeks of data. Sign in using PROFILE_DEMO_EMAIL and PROFILE_DEMO_PASSWORD.")
}
