package gormrepository

import (
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/VibeTeam/fitness-tracker-backend/workout/models"
	"github.com/VibeTeam/fitness-tracker-backend/workout/repository"
)

type gormTrainingRepository struct {
	db *gorm.DB
}

// NewTrainingRepository returns a GORM-backed Training repository.
func NewTrainingRepository(db *gorm.DB) repository.TrainingRepository {
	return &gormTrainingRepository{db: db}
}

func (r *gormTrainingRepository) Create(ctx context.Context, training *models.Training) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := bumpRevision(tx, training.UserID); err != nil {
			return err
		}
		return tx.Create(training).Error
	})
}

func (r *gormTrainingRepository) GetByID(ctx context.Context, id uint) (*models.Training, error) {
	var training models.Training
	err := r.withGraph(ctx).First(&training, id).Error
	if err != nil {
		return nil, err
	}
	return &training, nil
}

func (r *gormTrainingRepository) Update(ctx context.Context, training *models.Training) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := bumpRevision(tx, training.UserID); err != nil {
			return err
		}
		result := tx.Model(&models.Training{}).Where("id = ? AND user_id = ?", training.ID, training.UserID).Updates(map[string]any{"title": training.Title, "started_at": training.StartedAt})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		if err := deleteSessions(tx, training.ID); err != nil {
			return err
		}
		for i := range training.Sessions {
			training.Sessions[i].ID = 0
			training.Sessions[i].TrainingID = training.ID
			for j := range training.Sessions[i].Sets {
				training.Sessions[i].Sets[j].ID = 0
				training.Sessions[i].Sets[j].WorkoutSessionID = 0
			}
		}
		if len(training.Sessions) == 0 {
			return nil
		}
		return tx.Create(&training.Sessions).Error
	})
}

func (r *gormTrainingRepository) Delete(ctx context.Context, id uint) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var training models.Training
		if err := tx.First(&training, id).Error; err != nil {
			return err
		}
		if err := bumpRevision(tx, training.UserID); err != nil {
			return err
		}
		if err := deleteSessions(tx, id); err != nil {
			return err
		}
		return tx.Delete(&training).Error
	})
}

func (r *gormTrainingRepository) ListByUser(ctx context.Context, userID uint, limit int, cursor *time.Time) ([]*models.Training, error) {
	var trainings []*models.Training
	q := r.withGraph(ctx).
		Where("user_id = ?", userID).
		Order("started_at DESC").
		Order("id DESC").
		Limit(limit)
	if cursor != nil {
		q = q.Where("started_at < ?", *cursor)
	}
	err := q.Find(&trainings).Error
	return trainings, err
}

func (r *gormTrainingRepository) CountByUser(ctx context.Context, userID uint) (int, error) {
	var count int64
	err := r.db.WithContext(ctx).Model(&models.Training{}).Where("user_id = ?", userID).Count(&count).Error
	return int(count), err
}

func (r *gormTrainingRepository) CountByUserSince(ctx context.Context, userID uint, since time.Time) (int, error) {
	var count int64
	err := r.db.WithContext(ctx).
		Model(&models.Training{}).
		Where("user_id = ? AND started_at >= ?", userID, since).
		Count(&count).Error
	return int(count), err
}

func (r *gormTrainingRepository) withGraph(ctx context.Context) *gorm.DB {
	return r.db.WithContext(ctx).
		Preload("Sessions", func(db *gorm.DB) *gorm.DB {
			return db.Order("order_index ASC").Order("id ASC")
		}).
		Preload("Sessions.WorkoutType").
		Preload("Sessions.WorkoutType.MuscleGroup").
		Preload("Sessions.Sets", func(db *gorm.DB) *gorm.DB {
			return db.Order("set_number ASC").Order("id ASC")
		})
}

// ListByUserBetween uses a half-open interval [from, to).
func (r *gormTrainingRepository) ListByUserBetween(ctx context.Context, userID uint, from, to time.Time) ([]*models.Training, error) {
	var trainings []*models.Training
	err := r.withGraph(ctx).Where("user_id = ? AND started_at >= ? AND started_at < ?", userID, from, to).
		Order("started_at ASC").Order("id ASC").Find(&trainings).Error
	return trainings, err
}

func deleteSessions(tx *gorm.DB, id uint) error {
	sessions := tx.Model(&models.WorkoutSession{}).Select("id").Where("training_id = ?", id)
	if err := tx.Where("workout_session_id IN (?)", sessions).Delete(&models.WorkoutSet{}).Error; err != nil {
		return err
	}
	return tx.Where("training_id = ?", id).Delete(&models.WorkoutSession{}).Error
}
func bumpRevision(tx *gorm.DB, uid uint) error {
	revision := models.ProfileRevision{UserID: uid, Revision: 1}
	if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "user_id"}}, DoUpdates: clause.Assignments(map[string]any{"revision": gorm.Expr("profile_revisions.revision + 1")})}).Create(&revision).Error; err != nil {
		return err
	}
	return tx.Model(&models.CoachJob{}).Where("user_id = ? AND kind = ?", uid, "insight").Update("is_stale", true).Error
}
