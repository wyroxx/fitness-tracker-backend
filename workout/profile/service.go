package profile

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/VibeTeam/fitness-tracker-backend/workout/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const AlgorithmVersion = "coach_v4"

type Coach interface {
	Coach(context.Context, string, string) (string, error)
}
type Config struct {
	RequestsPerWindow int
	Window            time.Duration
	GenerationTimeout time.Duration
}

func DefaultConfig() Config {
	return Config{RequestsPerWindow: 20, Window: time.Hour, GenerationTimeout: 30 * time.Second}
}

type Service struct {
	DB     *gorm.DB
	Coach  Coach
	Config Config
	Now    func() time.Time
}

func New(db *gorm.DB, coach Coach, cfg Config) *Service {
	return &Service{DB: db, Coach: coach, Config: cfg, Now: time.Now}
}

type Error struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	Retryable  bool   `json:"retryable"`
	HTTPStatus int    `json:"-"`
	RetryAfter int    `json:"-"`
}

func (e *Error) Error() string { return e.Message }
func problem(status int, code, message string, retryable bool) *Error {
	return &Error{HTTPStatus: status, Code: code, Message: message, Retryable: retryable}
}
func NewID(prefix string) string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return prefix + hex.EncodeToString(b[:])
}
func digest(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

type Evidence struct {
	Metric        string `json:"metric"`
	MuscleGroupID uint   `json:"muscle_group_id"`
	Value         int    `json:"value"`
	PeriodStart   string `json:"period_start"`
	PeriodEnd     string `json:"period_end"`
}
type Insight struct {
	Status            string     `json:"status" enums:"pending,ready,insufficient_data,unavailable"`
	InsightID         *string    `json:"insight_id" extensions:"x-nullable"`
	GeneratedAt       *time.Time `json:"generated_at" extensions:"x-nullable"`
	DataRevision      string     `json:"data_revision"`
	IsStale           bool       `json:"is_stale"`
	Text              *string    `json:"text" extensions:"x-nullable"`
	Evidence          []Evidence `json:"evidence"`
	RetryAfterSeconds *int       `json:"retry_after_seconds" extensions:"x-nullable"`
	Error             *Error     `json:"error,omitempty"`
}

func retry(seconds int) *int { return &seconds }

type coachPeriod struct {
	Period
	Summary
	DirectSets   map[string]int `json:"direct_sets_by_muscle"`
	UnmappedSets int            `json:"unmapped_sets,omitempty"`
}

func summarizePeriod(o Overview) coachPeriod {
	sets := make(map[string]int, len(o.MuscleDistribution.Items))
	for _, group := range o.MuscleDistribution.Items {
		sets[group.Name] += group.SetsCount
	}
	return coachPeriod{Period: o.Period, Summary: o.Summary, DirectSets: sets, UnmappedSets: o.MuscleDistribution.UnmappedSets}
}

type coachProgress struct {
	Exercise string             `json:"exercise"`
	ByWeek   map[string]float64 `json:"estimated_1rm_kg_by_week_start"`
	Change   *Change            `json:"change,omitempty"`
}

// Only computed statistics are included in the context sent to the provider.
// IDs, training titles, names and email of the user are never part of this payload.
func (s *Snapshot) coachContext(locale string) (string, []Evidence, error) {
	weekly := s.Overview()
	six := s.overview(monday(s.AsOf, s.Location).AddDate(0, 0, -35))
	evidence := []Evidence{}
	for _, g := range weekly.MuscleDistribution.Items {
		evidence = append(evidence, Evidence{"direct_sets", g.MuscleGroupID, g.SetsCount, weekly.Period.StartDate, weekly.Period.EndDate})
	}
	progress := make([]coachProgress, 0, len(weekly.StrengthExercises))
	for _, e := range weekly.StrengthExercises {
		p, err := s.Progress(e.ExerciseID)
		if err != nil {
			return "", nil, err
		}
		byWeek := make(map[string]float64)
		for _, point := range p.Points {
			if point.Estimated1RMKg != nil {
				byWeek[point.WeekStart] = *point.Estimated1RMKg
			}
		}
		progress = append(progress, coachProgress{Exercise: e.Name, ByWeek: byWeek, Change: p.Change})
	}
	b, err := json.Marshal(struct {
		Locale   string          `json:"locale"`
		Timezone string          `json:"timezone"`
		Weekly   coachPeriod     `json:"last_seven_days"`
		SixWeek  coachPeriod     `json:"six_weeks"`
		Progress []coachProgress `json:"strength_progress,omitempty"`
	}{locale, weekly.Timezone, summarizePeriod(weekly), summarizePeriod(six), progress})
	if err != nil {
		return "", nil, problem(500, "INVALID_STATISTICS", "Training data cannot be represented as valid statistics", false)
	}
	return string(b), evidence, nil
}
func lockUser(tx *gorm.DB, uid uint) error {
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&models.ProfileRevision{UserID: uid}).Error; err != nil {
		return err
	}
	// An UPDATE is also a row lock on PostgreSQL; works with the SQLite test backend.
	return tx.Model(&models.ProfileRevision{}).Where("user_id = ?", uid).UpdateColumn("revision", gorm.Expr("revision")).Error
}
func (s *Service) rateLimit(tx *gorm.DB, uid uint) error {
	now := s.Now().UTC()
	var count int64
	if err := tx.Model(&models.CoachJob{}).Where("user_id = ? AND created_at > ?", uid, now.Add(-s.Config.Window)).Count(&count).Error; err != nil {
		return err
	}
	if count >= int64(s.Config.RequestsPerWindow) {
		var first models.CoachJob
		if err := tx.Where("user_id = ? AND created_at > ?", uid, now.Add(-s.Config.Window)).Order("created_at").First(&first).Error; err != nil {
			return err
		}
		e := problem(429, "RATE_LIMITED", "Too many coach requests", true)
		e.RetryAfter = int(first.CreatedAt.Add(s.Config.Window).Sub(now).Seconds()) + 1
		return e
	}
	return nil
}
func (s *Service) Insight(ctx context.Context, uid uint, snapshot *Snapshot, locale string) (Insight, error) {
	result := Insight{Status: "insufficient_data", DataRevision: snapshot.Revision, Evidence: []Evidence{}}
	if snapshot.overview(monday(snapshot.AsOf, snapshot.Location).AddDate(0, 0, -35)).Summary.SetsCount == 0 {
		return result, nil
	}
	if s.Coach == nil {
		result.Status = "unavailable"
		result.Error = problem(503, "AI_NOT_CONFIGURED", "AI coach is unavailable", false)
		return result, nil
	}
	key := digest([]any{uid, snapshot.Revision, snapshot.AsOf.In(snapshot.Location).Format(time.DateOnly), snapshot.Location.String(), locale, AlgorithmVersion, snapshot.Exercises, snapshot.Groups})
	contextJSON, evidence, err := snapshot.coachContext(locale)
	if err != nil {
		return result, err
	}
	encodedEvidence, _ := json.Marshal(evidence)
	var job models.CoachJob
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockUser(tx, uid); err != nil {
			return err
		}
		err := tx.Where("cache_key = ? AND user_id = ?", key, uid).First(&job).Error
		if err == nil {
			if job.Status == "failed" && !job.UpdatedAt.Add(time.Minute).After(s.Now()) {
				if err := s.rateLimit(tx, uid); err != nil {
					return err
				}
				// Count each provider retry against the same generation budget.
				attempt := models.CoachJob{ID: NewID("attempt-"), UserID: uid, Kind: "rate_limit", Status: "completed", CreatedAt: s.Now().UTC()}
				if err := tx.Create(&attempt).Error; err != nil {
					return err
				}
				if err := tx.Model(&job).Updates(map[string]any{"status": "pending", "error_code": "", "lease_until": time.Time{}, "lease_token": ""}).Error; err != nil {
					return err
				}
				job.Status = "pending"
				return nil
			}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := s.rateLimit(tx, uid); err != nil {
			return err
		}
		job = models.CoachJob{ID: NewID("insight-"), UserID: uid, Kind: "insight", CacheKey: &key, Status: "pending", Timezone: snapshot.Location.String(), Locale: locale, DataRevision: snapshot.Revision, ContextJSON: contextJSON, EvidenceJSON: string(encodedEvidence), CreatedAt: s.Now().UTC(), UpdatedAt: s.Now().UTC()}
		var revision models.ProfileRevision
		if err := tx.First(&revision, "user_id = ?", uid).Error; err != nil {
			return err
		}
		job.IsStale = strconv.FormatUint(revision.Revision, 10) != snapshot.Revision
		return tx.Create(&job).Error
	})
	if err != nil {
		return result, err
	}
	result.IsStale = job.IsStale
	result.DataRevision = job.DataRevision
	switch job.Status {
	case "completed":
		result.Status = "ready"
		result.InsightID = &job.ID
		result.Text = &job.Text
		result.GeneratedAt = job.GeneratedAt
		_ = json.Unmarshal([]byte(job.EvidenceJSON), &result.Evidence)
	case "failed":
		result.Status = "unavailable"
		result.RetryAfterSeconds = retry(60)
		result.Error = problem(503, job.ErrorCode, "AI coach is temporarily unavailable", true)
	default:
		result.Status = "pending"
		result.RetryAfterSeconds = retry(2)
	}
	return result, nil
}

// Run is a durable queue worker. Cancel its context on shutdown. Pending jobs
// with expired leases are retried after crashes; publication is transactional.
func (s *Service) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if worked, err := s.ProcessOne(ctx); err == nil && worked {
			continue
		} else if err != nil && ctx.Err() == nil {
			log.Print("coach worker: queue operation failed; will retry")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
func (s *Service) ProcessOne(ctx context.Context) (bool, error) {
	var job models.CoachJob
	now := s.Now().UTC()
	query := s.DB.WithContext(ctx).Where("kind = 'insight' AND status = 'pending' AND (lease_until IS NULL OR lease_until <= ?)", now).Order("created_at, id").Limit(1).Find(&job)
	if query.Error != nil {
		return false, query.Error
	}
	if query.RowsAffected == 0 {
		return false, nil
	}
	var err error
	token := NewID("lease-")
	claim := s.DB.WithContext(ctx).Model(&models.CoachJob{}).Where("id = ? AND status = 'pending' AND (lease_until IS NULL OR lease_until <= ?)", job.ID, now).Updates(map[string]any{"lease_token": token, "lease_until": now.Add(s.Config.GenerationTimeout + 30*time.Second)})
	if claim.Error != nil {
		return false, claim.Error
	}
	if claim.RowsAffected == 0 {
		return false, nil
	}
	callCtx, cancel := context.WithTimeout(ctx, s.Config.GenerationTimeout)
	var answer string
	var generationErr error
	if s.Coach == nil {
		generationErr = errors.New("not configured")
	} else {
		// An empty question selects the opening profile summary.
		answer, generationErr = s.Coach.Coach(callCtx, job.ContextJSON, "")
	}
	cancel()
	if ctx.Err() != nil {
		return true, ctx.Err()
	} // Let the lease expire; do not publish after shutdown.
	if strings.TrimSpace(answer) == "" {
		generationErr = errors.New("empty response")
	}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Lock against concurrent training invalidation.
		if err := lockUser(tx, job.UserID); err != nil {
			return err
		}
		var current models.CoachJob
		if err := tx.First(&current, "id = ?", job.ID).Error; err != nil {
			return err
		}
		if current.Status != "pending" || current.LeaseToken != token {
			return nil
		}
		updates := map[string]any{"status": "failed", "error_code": "AI_PROVIDER_UNAVAILABLE", "lease_token": ""}
		if generationErr == nil {
			at := s.Now().UTC()
			updates = map[string]any{"status": "completed", "text": answer, "generated_at": at, "error_code": "", "lease_token": ""}
		}
		return tx.Model(&models.CoachJob{}).Where("id = ? AND lease_token = ? AND status = 'pending'", job.ID, token).Updates(updates).Error
	})
	return true, err
}

// Ask answers one independent question synchronously. Persist only a quota slot,
// never the user's prompt, computed question context or provider response.
func (s *Service) Ask(ctx context.Context, uid uint, snapshot *Snapshot, question, locale string) (string, error) {
	if s.Coach == nil {
		return "", problem(503, "AI_NOT_CONFIGURED", "AI coach is unavailable", false)
	}
	data, _, err := snapshot.coachContext(locale)
	if err != nil {
		return "", err
	}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockUser(tx, uid); err != nil {
			return err
		}
		if err := s.rateLimit(tx, uid); err != nil {
			return err
		}
		return tx.Create(&models.CoachJob{ID: NewID("quota-"), UserID: uid, Kind: "rate_limit", Status: "completed", CreatedAt: s.Now().UTC()}).Error
	})
	if err != nil {
		return "", err
	}
	callCtx, cancel := context.WithTimeout(ctx, s.Config.GenerationTimeout)
	defer cancel()
	answer, err := s.Coach.Coach(callCtx, data, question)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(callCtx.Err(), context.DeadlineExceeded) {
		return "", problem(503, "AI_TIMEOUT", "AI coach response timed out", true)
	}
	if err != nil || callCtx.Err() != nil || strings.TrimSpace(answer) == "" {
		return "", problem(503, "AI_PROVIDER_UNAVAILABLE", "AI coach is temporarily unavailable", true)
	}
	return answer, nil
}
