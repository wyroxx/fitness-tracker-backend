package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/VibeTeam/fitness-tracker-backend/shared/middleware"
	"github.com/VibeTeam/fitness-tracker-backend/user/auth"
	"github.com/VibeTeam/fitness-tracker-backend/workout/handler"
	"github.com/VibeTeam/fitness-tracker-backend/workout/models"
	"github.com/VibeTeam/fitness-tracker-backend/workout/profile"
	"github.com/VibeTeam/fitness-tracker-backend/workout/repository/gormrepository"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type fakeCoach struct {
	question, history string
	err               error
	calls             int
}

func (f *fakeCoach) Coach(_ context.Context, history, question string) (string, error) {
	f.calls++
	f.history = history
	f.question = question
	return "Keep tracking your progress.", f.err
}
func ptr[T any](v T) *T { return &v }

type profileFixture struct {
	r        *gin.Engine
	db       *gorm.DB
	service  *profile.Service
	coach    *fakeCoach
	now      time.Time
	exercise models.WorkoutType
	group    models.MuscleGroup
}

func newProfileFixture(t *testing.T) *profileFixture {
	r, db := testRouter(t)
	coach := &fakeCoach{}
	now := time.Date(2026, 11, 23, 17, 0, 0, 0, time.UTC)
	service := profile.New(db, coach, profile.DefaultConfig())
	service.Now = func() time.Time { return now }
	handler.NewProfileHandler(service).RegisterRoutes(r, func(c *gin.Context) {
		uid := uint(1)
		if c.GetHeader("Test-User") == "2" {
			uid = 2
		}
		c.Set("user_id", uid)
	})
	f := &profileFixture{r: r, db: db, service: service, coach: coach, now: now, group: models.MuscleGroup{Name: "Chest"}}
	require.NoError(t, db.Create(&f.group).Error)
	require.NoError(t, db.Create(&models.MuscleGroup{Name: "Back"}).Error)
	f.exercise = models.WorkoutType{Name: "Bench", MuscleGroupID: f.group.ID, SupportsEstimated1RM: true}
	require.NoError(t, db.Create(&f.exercise).Error)
	return f
}
func (f *profileFixture) request(t *testing.T, method, path, body string, status int, user uint) map[string]any {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Test-User", fmt.Sprint(user))
	w := httptest.NewRecorder()
	f.r.ServeHTTP(w, req)
	require.Equal(t, status, w.Code, w.Body.String())
	if status == 204 {
		return nil
	}
	var out map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	return out
}
func (f *profileFixture) seed(t *testing.T, uid uint, at time.Time, sets ...models.WorkoutSet) *models.Training {
	t.Helper()
	tr := &models.Training{UserID: uid, Title: "Private workout title", StartedAt: at, Sessions: []models.WorkoutSession{{UserID: uid, WorkoutTypeID: f.exercise.ID, Datetime: at, Sets: sets}}}
	require.NoError(t, gormrepository.NewTrainingRepository(f.db).Create(context.Background(), tr))
	return tr
}
func TestProfileStatisticsContract(t *testing.T) {
	f := newProfileFixture(t)
	f.seed(t, 1, f.now.AddDate(0, 0, -35), models.WorkoutSet{Weight: ptr(60.0), Reps: ptr(10)})
	f.seed(t, 1, f.now.AddDate(0, 0, -1), models.WorkoutSet{Weight: ptr(75.5), Reps: ptr(10)}, models.WorkoutSet{Reps: ptr(8)}, models.WorkoutSet{Weight: ptr(0.0), Reps: ptr(8)}, models.WorkoutSet{Weight: ptr(999.0), Reps: ptr(5), IsWarmup: true}, models.WorkoutSet{Weight: ptr(999.0), Reps: ptr(5), IsCompleted: ptr(false)}, models.WorkoutSet{})
	f.seed(t, 2, f.now.AddDate(0, 0, -1), models.WorkoutSet{Weight: ptr(999.0), Reps: ptr(5)})
	f.seed(t, 1, f.now.Add(time.Hour), models.WorkoutSet{Weight: ptr(999.0), Reps: ptr(5)})
	o := f.request(t, "GET", "/profile/overview?timezone=Europe%2FMoscow", "", 200, 1)
	require.Equal(t, "2026-11-17", o["period"].(map[string]any)["start_date"])
	summary := o["summary"].(map[string]any)
	require.EqualValues(t, 1, summary["workouts_count"])
	require.EqualValues(t, 3, summary["sets_count"])
	require.EqualValues(t, 755, summary["volume_kg"])
	require.EqualValues(t, 2, summary["volume_sets_count"])
	groups := o["muscle_distribution"].(map[string]any)["items"].([]any)
	require.Len(t, groups, 2)
	require.EqualValues(t, 0, groups[1].(map[string]any)["sets_count"])
	p := f.request(t, "GET", fmt.Sprintf("/profile/strength-progress?timezone=Europe%%2FMoscow&exercise_id=%d", f.exercise.ID), "", 200, 1)
	points := p["points"].([]any)
	require.Len(t, points, 6)
	require.EqualValues(t, 80, points[0].(map[string]any)["estimated_1rm_kg"])
	require.Nil(t, points[1].(map[string]any)["estimated_1rm_kg"])
	require.EqualValues(t, 100.7, points[4].(map[string]any)["estimated_1rm_kg"])
	require.EqualValues(t, 25.8, p["change"].(map[string]any)["percent"])
	require.Equal(t, "ready", p["status"])
	f.request(t, "GET", "/profile/strength-progress?timezone=UTC&exercise_id=9999", "", 404, 1)
	for _, path := range []string{"/profile/overview", "/profile/overview?timezone=Local", "/profile/overview?timezone=Bad/Zone", "/profile/strength-progress?timezone=UTC", "/profile/strength-progress?timezone=UTC&exercise_id=-1"} {
		bad := f.request(t, "GET", path, "", 422, 1)
		require.NotEmpty(t, bad["error"].(map[string]any)["request_id"])
	}
}
func TestTrainingMutationsRefreshProfile(t *testing.T) {
	f := newProfileFixture(t)
	date := "2026-11-23T12:00:00Z"
	body := fmt.Sprintf(`{"title":"Test","started_at":%q,"sessions":[{"title":"Test","started_at":%q,"exercises":[{"id":%d,"name":"Bench","sets":[{"weight":52.5,"reps":10}]}]}]}`, date, date, f.exercise.ID)
	created := f.request(t, "POST", "/trainings", body, 201, 1)
	id := uint(created["id"].(float64))
	o := f.request(t, "GET", "/profile/overview?timezone=UTC", "", 200, 1)
	require.EqualValues(t, 525, o["summary"].(map[string]any)["volume_kg"])
	rev := o["data_revision"]
	pending := f.request(t, "GET", "/profile/coach/insight?timezone=UTC&locale=en", "", 200, 1)
	require.Equal(t, "pending", pending["status"])
	f.request(t, "PUT", fmt.Sprintf("/trainings/%d", id), strings.Replace(body, "52.5", "62.5", 1), 200, 1)
	o = f.request(t, "GET", "/profile/overview?timezone=UTC", "", 200, 1)
	require.EqualValues(t, 625, o["summary"].(map[string]any)["volume_kg"])
	require.NotEqual(t, rev, o["data_revision"])
	rev = o["data_revision"]
	var job models.CoachJob
	require.NoError(t, f.db.First(&job).Error)
	require.True(t, job.IsStale)
	// Only one training, even when replacing its nested exercise sessions.
	require.EqualValues(t, 1, o["summary"].(map[string]any)["workouts_count"])
	f.request(t, "DELETE", fmt.Sprintf("/trainings/%d", id), "", 204, 1)
	o = f.request(t, "GET", "/profile/overview?timezone=UTC", "", 200, 1)
	require.EqualValues(t, 0, o["summary"].(map[string]any)["sets_count"])
	require.NotEqual(t, rev, o["data_revision"])
	var sets int64
	require.NoError(t, f.db.Model(&models.WorkoutSet{}).Count(&sets).Error)
	require.Zero(t, sets)
}
func TestCoachSynchronousQuestionsAreIndependent(t *testing.T) {
	f := newProfileFixture(t)
	f.seed(t, 1, f.now.Add(-time.Hour), models.WorkoutSet{Weight: ptr(60.0), Reps: ptr(10)})
	f.seed(t, 2, f.now.Add(-time.Hour), models.WorkoutSet{Weight: ptr(999.0), Reps: ptr(10)})
	body := `{"question":" Как улучшить жим? ","timezone":"Europe/Moscow","locale":"ru"}`
	response := f.request(t, "POST", "/profile/coach/messages", body, 200, 1)
	require.Equal(t, "Keep tracking your progress.", response["answer"])
	require.Equal(t, "1", response["data_revision"])
	require.Len(t, response, 2)
	require.Equal(t, "Как улучшить жим?", f.coach.question)
	var stats map[string]any
	require.NoError(t, json.Unmarshal([]byte(f.coach.history), &stats))
	require.Equal(t, "ru", stats["locale"])
	require.Equal(t, "Europe/Moscow", stats["timezone"])
	weekly := stats["last_seven_days"].(map[string]any)
	require.EqualValues(t, 600, weekly["volume_kg"])
	require.EqualValues(t, 1, weekly["direct_sets_by_muscle"].(map[string]any)["Chest"])
	require.NotContains(t, weekly, "strength_exercises")
	require.NotContains(t, f.coach.history, "source_workout_id")
	require.NotContains(t, f.coach.history, "data_revision")
	require.NotContains(t, f.coach.history, "999")
	require.NotContains(t, f.coach.history, "Private workout title")
	require.NotContains(t, f.coach.history, "user_id")
	f.request(t, "POST", "/profile/coach/messages", `{"question":"Another independent question"}`, 200, 1)
	require.NotContains(t, f.coach.history, "Как улучшить жим?")
	require.NotContains(t, f.coach.history, "Keep tracking your progress.")
	require.NotContains(t, f.coach.history, "conversation")
	// Identical requests are independent generations, without idempotency/polling.
	f.request(t, "POST", "/profile/coach/messages", body, 200, 1)
	require.Equal(t, 3, f.coach.calls)
	var jobs []models.CoachJob
	require.NoError(t, f.db.Find(&jobs).Error)
	require.Len(t, jobs, 3)
	for _, job := range jobs {
		require.Equal(t, "rate_limit", job.Kind)
		require.Equal(t, "completed", job.Status)
		require.Empty(t, job.ContextJSON)
		require.Empty(t, job.Text)
	}
	worked, err := f.service.ProcessOne(context.Background())
	require.NoError(t, err)
	require.False(t, worked)
	require.False(t, f.db.Migrator().HasTable("coach_messages"))
	for _, route := range f.r.Routes() {
		require.NotEqual(t, "/coach/messages", route.Path)
		require.NotEqual(t, "/coach/requests/:request_id", route.Path)
	}
	// Preserve the original automatic overview request as well.
	f.request(t, "POST", "/profile/coach/messages", `{}`, 200, 1)
	require.Empty(t, f.coach.question)
	require.NoError(t, json.Unmarshal([]byte(f.coach.history), &stats))
	require.Equal(t, "en", stats["locale"])
	require.Equal(t, "UTC", stats["timezone"])
}
func TestCoachQuestionValidation(t *testing.T) {
	f := newProfileFixture(t)
	for _, body := range []string{`{"question":"   "}`, `{"question":12}`, `{"question":"Hi","timezone":""}`, `{"question":"Hi","timezone":"Bad/Zone"}`, `{"question":"Hi","locale":""}`, `{"question":"Hi","locale":"not a locale"}`, `{"text":"obsolete"}`, `{"question":"` + strings.Repeat("я", 2001) + `"}`, `{"question":"` + strings.Repeat("x", 17000) + `"}`} {
		f.request(t, "POST", "/profile/coach/messages", body, 422, 1)
	}
	require.Zero(t, f.coach.calls)
	f.request(t, "POST", "/profile/coach/messages", `{"question":"  `+strings.Repeat("я", 2000)+`  "}`, 200, 1)
	f.service.Coach = nil
	unavailable := f.request(t, "POST", "/profile/coach/messages", `{"question":"Hi"}`, 503, 1)
	require.Equal(t, "AI_NOT_CONFIGURED", unavailable["error"].(map[string]any)["code"])
}
func TestCoachInsightCacheFailureAndRateLimit(t *testing.T) {
	f := newProfileFixture(t)
	path := "/profile/coach/insight?timezone=UTC&locale=en"
	require.Equal(t, "insufficient_data", f.request(t, "GET", path, "", 200, 1)["status"])
	f.seed(t, 1, f.now.Add(-time.Hour), models.WorkoutSet{Weight: ptr(70.0), Reps: ptr(5)})
	require.Equal(t, "pending", f.request(t, "GET", path, "", 200, 1)["status"])
	_, err := f.service.ProcessOne(context.Background())
	require.NoError(t, err)
	ready := f.request(t, "GET", path, "", 200, 1)
	require.Equal(t, "ready", ready["status"])
	require.NotEmpty(t, ready["evidence"])
	require.Equal(t, ready, f.request(t, "GET", path, "", 200, 1))
	require.Equal(t, 1, f.coach.calls)
	require.Equal(t, "pending", f.request(t, "GET", strings.Replace(path, "locale=en", "locale=ru", 1), "", 200, 1)["status"])
	f.coach.err = errors.New("provider secret must never escape")
	_, err = f.service.ProcessOne(context.Background())
	require.NoError(t, err)
	failure := f.request(t, "GET", strings.Replace(path, "locale=en", "locale=ru", 1), "", 200, 1)
	require.Equal(t, "unavailable", failure["status"])
	require.NotContains(t, fmt.Sprint(failure), "secret")
	require.Equal(t, true, failure["error"].(map[string]any)["retryable"])
	body := `{"question":"Advice?","timezone":"UTC","locale":"en"}`
	failed := f.request(t, "POST", "/profile/coach/messages", body, 503, 1)
	require.Equal(t, "AI_PROVIDER_UNAVAILABLE", failed["error"].(map[string]any)["code"])
	require.NotContains(t, fmt.Sprint(failed), "secret")
	f.service.Config.RequestsPerWindow = 3
	w := httptest.NewRecorder()
	f.r.ServeHTTP(w, httptest.NewRequest("POST", "/profile/coach/messages", strings.NewReader(body)))
	require.Equal(t, 429, w.Code, w.Body.String())
	require.NotEmpty(t, w.Header().Get("Retry-After"))
	// Cached automatic insights do not consume the exhausted generation quota.
	require.Equal(t, ready, f.request(t, "GET", path, "", 200, 1))
	// Another user's quota remains independent.
	f.coach.err = nil
	f.request(t, "POST", "/profile/coach/messages", body, 200, 2)

}
func TestProfileAuthentication(t *testing.T) {
	_, db := testRouter(t)
	r := gin.New()
	service := profile.New(db, nil, profile.DefaultConfig())
	manager := auth.NewManager("access", "refresh", time.Hour, time.Hour)
	handler.NewProfileHandler(service).RegisterRoutes(r, middleware.Auth(manager))
	for _, path := range []string{"/profile/overview?timezone=UTC", "/profile/strength-progress?timezone=UTC&exercise_id=1", "/profile/coach/insight?timezone=UTC&locale=en", "/profile/coach/messages"} {
		w := httptest.NewRecorder()
		method := "GET"
		if path == "/profile/coach/messages" {
			method = "POST"
		}
		r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		require.Equal(t, 401, w.Code)
		require.Contains(t, w.Body.String(), `"code":"UNAUTHORIZED"`)
		require.Contains(t, w.Body.String(), `"request_id":"req-`)
	}
}

type blockingCoach struct {
	started chan struct{}
	release chan struct{}
}

func (b *blockingCoach) Coach(ctx context.Context, _, _ string) (string, error) {
	close(b.started)
	select {
	case <-b.release:
		return "Done", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
func TestCoachLeasePreventsDuplicatePublication(t *testing.T) {
	f := newProfileFixture(t)
	sqlDB, err := f.db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	b := &blockingCoach{started: make(chan struct{}), release: make(chan struct{})}
	f.service.Coach = b
	f.seed(t, 1, f.now.Add(-time.Hour), models.WorkoutSet{Weight: ptr(60.0), Reps: ptr(10)})
	f.request(t, "GET", "/profile/coach/insight?timezone=UTC&locale=en", "", 200, 1)
	result := make(chan error, 1)
	go func() { _, err := f.service.ProcessOne(context.Background()); result <- err }()
	select {
	case <-b.started:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not start")
	}
	second := profile.New(f.db, b, profile.DefaultConfig())
	second.Now = f.service.Now
	worked, err := second.ProcessOne(context.Background())
	require.NoError(t, err)
	require.False(t, worked)
	close(b.release)
	require.NoError(t, <-result)
	var count int64
	require.NoError(t, f.db.Model(&models.CoachJob{}).Where("kind = 'insight' AND status = 'completed'").Count(&count).Error)
	require.EqualValues(t, 1, count)
}
func TestCoachExpiredLeaseAndDayRollover(t *testing.T) {
	f := newProfileFixture(t)
	f.seed(t, 1, f.now.Add(-time.Hour), models.WorkoutSet{Weight: ptr(60.0), Reps: ptr(10)})
	path := "/profile/coach/insight?timezone=UTC&locale=en"
	f.request(t, "GET", path, "", 200, 1)
	require.NoError(t, f.db.Model(&models.CoachJob{}).Where("kind = 'insight'").Updates(map[string]any{"lease_token": "crashed-worker", "lease_until": f.now.Add(-time.Minute)}).Error)
	worked, err := f.service.ProcessOne(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	old := f.request(t, "GET", path, "", 200, 1)
	require.Equal(t, "ready", old["status"])
	next := f.now.AddDate(0, 0, 1)
	f.service.Now = func() time.Time { return next }
	fresh := f.request(t, "GET", path, "", 200, 1)
	require.Equal(t, "pending", fresh["status"])
	require.Equal(t, old["data_revision"], fresh["data_revision"])
}
func TestSavedTrainingAndForeignTrainingUpdate(t *testing.T) {
	f := newProfileFixture(t)
	tr := f.seed(t, 2, f.now.Add(-time.Hour), models.WorkoutSet{Reps: ptr(8)})
	body := fmt.Sprintf(`{"title":"Saved","started_at":"2026-11-23T12:00:00Z","sessions":[{"title":"Saved","started_at":"2026-11-23T12:00:00Z","exercises":[{"id":%d,"name":"Bench","sets":[{"weight":52.5,"reps":10,"is_completed":false,"is_warmup":true}]}]}]}`, f.exercise.ID)
	f.request(t, "PUT", fmt.Sprintf("/trainings/%d", tr.ID), body, 404, 1)
	created := f.request(t, "POST", "/trainings", body, 201, 1)
	require.NotContains(t, created, "status")
	set := created["exercises"].([]any)[0].(map[string]any)["sets"].([]any)[0].(map[string]any)
	require.Equal(t, false, set["is_completed"])
	require.Equal(t, true, set["is_warmup"])
	o := f.request(t, "GET", "/profile/overview?timezone=UTC", "", 200, 1)
	require.EqualValues(t, 1, o["summary"].(map[string]any)["workouts_count"])
}

func TestCoachSynchronousTimeoutAndCancellation(t *testing.T) {
	f := newProfileFixture(t)
	b := &blockingCoach{started: make(chan struct{}), release: make(chan struct{})}
	f.service.Coach = b
	f.service.Config.GenerationTimeout = 20 * time.Millisecond
	failure := f.request(t, "POST", "/profile/coach/messages", `{"question":"Advice?"}`, 503, 1)
	detail := failure["error"].(map[string]any)
	require.Equal(t, "AI_TIMEOUT", detail["code"])
	require.Equal(t, true, detail["retryable"])
	b = &blockingCoach{started: make(chan struct{}), release: make(chan struct{})}
	f.service.Coach = b
	f.service.Config.GenerationTimeout = time.Minute
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request := httptest.NewRequest("POST", "/profile/coach/messages", strings.NewReader(`{"question":"Advice?"}`)).WithContext(ctx)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { f.r.ServeHTTP(w, request); close(done) }()
	select {
	case <-b.started:
	case <-time.After(time.Second):
		t.Fatal("provider did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("request cancellation did not reach provider")
	}
	require.Equal(t, 503, w.Code)
	worked, err := f.service.ProcessOne(context.Background())
	require.NoError(t, err)
	require.False(t, worked)
}

func TestLegacyOverflowReturnsJSONErrorAndDoesNotCallAI(t *testing.T) {
	f := newProfileFixture(t)
	// Simulate a record saved before validation was added. Do not mutate real data.
	f.seed(t, 1, f.now.Add(-time.Hour), models.WorkoutSet{Weight: ptr(1e308), Reps: ptr(10)})
	paths := []string{"/profile/overview?timezone=UTC", fmt.Sprintf("/profile/strength-progress?timezone=UTC&exercise_id=%d", f.exercise.ID), "/profile/coach/insight?timezone=UTC&locale=en"}
	for _, path := range paths {
		response := f.request(t, "GET", path, "", 500, 1)
		detail := response["error"].(map[string]any)
		require.Equal(t, "INVALID_STATISTICS", detail["code"])
		require.NotEmpty(t, detail["request_id"])
		require.Equal(t, false, detail["retryable"])
	}
	f.request(t, "POST", "/profile/coach/messages", `{"question":"Advice?"}`, 500, 1)
	require.Zero(t, f.coach.calls)
	var jobs int64
	require.NoError(t, f.db.Model(&models.CoachJob{}).Count(&jobs).Error)
	require.Zero(t, jobs)
}
func TestSetBoundsOnCreateAndReplace(t *testing.T) {
	f := newProfileFixture(t)
	date := "2026-11-23T12:00:00Z"
	body := fmt.Sprintf(`{"title":"Limits","started_at":%q,"sessions":[{"title":"Limits","started_at":%q,"exercises":[{"id":%d,"name":"Bench","sets":[{"weight":500,"reps":100}]}]}]}`, date, date, f.exercise.ID)
	created := f.request(t, "POST", "/trainings", body, 201, 1)
	id := uint(created["id"].(float64))
	before := f.request(t, "GET", "/profile/overview?timezone=UTC", "", 200, 1)
	require.EqualValues(t, 50000, before["summary"].(map[string]any)["volume_kg"])
	for _, bad := range []string{strings.Replace(body, `"weight":500`, `"weight":500.1`, 1), strings.Replace(body, `"weight":500`, `"weight":1e308`, 1), strings.Replace(body, `"reps":100`, `"reps":101`, 1)} {
		f.request(t, "PUT", fmt.Sprintf("/trainings/%d", id), bad, 400, 1)
	}
	after := f.request(t, "GET", "/profile/overview?timezone=UTC", "", 200, 1)
	require.Equal(t, before["summary"], after["summary"])
	require.Equal(t, before["data_revision"], after["data_revision"])
}
