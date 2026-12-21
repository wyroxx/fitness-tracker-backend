package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/VibeTeam/fitness-tracker-backend/shared/middleware"
	"github.com/VibeTeam/fitness-tracker-backend/workout/profile"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type ProfileCoach = profile.Coach
type ProfileHandler struct{ service *profile.Service }

func NewProfileHandler(service *profile.Service) *ProfileHandler {
	return &ProfileHandler{service: service}
}
func (h *ProfileHandler) RegisterRoutes(r *gin.Engine, auth gin.HandlerFunc) {
	format := func(c *gin.Context) {
		c.Set("structured_errors", true)
		c.Set("request_id", profile.NewID("req-"))
		c.Header("X-Request-ID", c.GetString("request_id"))
		c.Next()
	}
	requireUser := func(c *gin.Context) {
		if uid, ok := middleware.UserID(c); !ok || uid == 0 {
			middleware.APIError(c, 401, "UNAUTHORIZED", "Authentication required", false)
			return
		}
		c.Next()
	}
	g := r.Group("/profile", format, auth, requireUser)
	g.GET("/overview", h.overview)
	g.GET("/strength-progress", h.strengthProgress)
	g.GET("/coach/insight", h.insight)
	g.POST("/coach/messages", h.coachMessage)
}
func profileError(c *gin.Context, err error) {
	var api *profile.Error
	if errors.As(err, &api) {
		if api.RetryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(api.RetryAfter))
		}
		middleware.APIError(c, api.HTTPStatus, api.Code, api.Message, api.Retryable)
		return
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		middleware.APIError(c, 404, "NOT_FOUND", "Resource not found", false)
		return
	}
	middleware.APIError(c, 503, "SERVICE_UNAVAILABLE", "Service temporarily unavailable", true)
}

// Encode before writing headers: legacy/corrupt numeric data must never produce
// a successful response with an empty body when JSON rejects NaN or Infinity.
func writeProfileJSON(c *gin.Context, result any) {
	body, err := json.Marshal(result)
	if err != nil {
		middleware.APIError(c, 500, "INVALID_STATISTICS", "Training data cannot be represented as valid statistics", false)
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", body)
}

func invalid(c *gin.Context, message string) {
	middleware.APIError(c, 422, "INVALID_PARAMETERS", message, false)
}
func (h *ProfileHandler) snapshot(c *gin.Context) (*profile.Snapshot, bool) {
	loc, err := profile.Location(c.Query("timezone"))
	if err != nil {
		middleware.APIError(c, 422, "INVALID_TIMEZONE", "Unknown timezone", false)
		return nil, false
	}
	uid, _ := middleware.UserID(c)
	snapshot, err := h.service.Snapshot(c.Request.Context(), uid, loc)
	if err != nil {
		profileError(c, err)
		return nil, false
	}
	return snapshot, true
}

var localePattern = regexp.MustCompile(`^[a-zA-Z]{2,3}(-[a-zA-Z0-9]{2,8})*$`)

func validLocale(value string) bool { return len(value) <= 35 && localePattern.MatchString(value) }

// @Summary Profile overview in the user's timezone
// @Description Today plus six preceding local calendar days, through as_of. Includes all catalog muscle groups and eligible strength exercises from six calendar weeks.
// @Tags profile
// @Security BearerAuth
// @Produce json
// @Param timezone query string true "IANA timezone" example(Europe/Moscow)
// @Success 200 {object} profile.Overview
// @Failure 401,422,500,503 {object} middleware.ErrorEnvelope
// @Router /profile/overview [get]
func (h *ProfileHandler) overview(c *gin.Context) {
	snapshot, ok := h.snapshot(c)
	if ok {
		writeProfileJSON(c, snapshot.Overview())
	}
}

// @Summary Six calendar weeks of estimated 1RM
// @Description Six Monday-based points; missing values are null. Epley for 2–10 reps; actual weight for one rep. Explicit exercise eligibility required. Ties prefer later training then lower set ID. Change uses unrounded weekly maxima.
// @Tags profile
// @Security BearerAuth
// @Produce json
// @Param timezone query string true "IANA timezone"
// @Param exercise_id query int true "Catalog exercise ID"
// @Success 200 {object} profile.Progress
// @Failure 401,404,422,500,503 {object} middleware.ErrorEnvelope
// @Router /profile/strength-progress [get]
func (h *ProfileHandler) strengthProgress(c *gin.Context) {
	id, err := strconv.ParseUint(c.Query("exercise_id"), 10, 32)
	if err != nil || id == 0 {
		invalid(c, "exercise_id must be a positive integer")
		return
	}
	snapshot, ok := h.snapshot(c)
	if !ok {
		return
	}
	result, err := snapshot.Progress(uint(id))
	if err != nil {
		profileError(c, err)
		return
	}
	writeProfileJSON(c, result)
}

// @Summary Asynchronous AI coach insight
// @Description Returns ready, pending (poll after retry_after_seconds), insufficient_data or unavailable. Cache depends on user, revision, local date, timezone, locale and algorithm version.
// @Tags profile
// @Security BearerAuth
// @Produce json
// @Param timezone query string true "IANA timezone"
// @Param locale query string true "Language tag" example(en)
// @Success 200 {object} profile.Insight
// @Failure 401,422,429,500,503 {object} middleware.ErrorEnvelope
// @Router /profile/coach/insight [get]
func (h *ProfileHandler) insight(c *gin.Context) {
	locale := c.Query("locale")
	if !validLocale(locale) {
		invalid(c, "locale must be a language tag")
		return
	}
	snapshot, ok := h.snapshot(c)
	if !ok {
		return
	}
	uid, _ := middleware.UserID(c)
	r, err := h.service.Insight(c.Request.Context(), uid, snapshot, locale)
	if err != nil {
		profileError(c, err)
		return
	}
	c.JSON(200, r)
}

// Optional fields retain support for the original {"question":"..."} and {} payloads.
type coachRequest struct {
	Question *string `json:"question" maxLength:"2000"`
	Timezone *string `json:"timezone" example:"Europe/Moscow"`
	Locale   *string `json:"locale" example:"ru"`
}
type coachResponse struct {
	Answer       string `json:"answer"`
	DataRevision string `json:"data_revision"`
}

// @Summary Ask the AI coach without storing a conversation
// @Description Returns the answer synchronously using the current user's six-week statistics. Each question is independent; prompts and answers are not stored. Trimmed questions must contain 1–2000 characters. For older clients, omitted question requests an overview, omitted timezone defaults to UTC and omitted locale to en. Requests, including retries, consume the generation quota. Provider failures/timeouts return a retryable 503.
// @Tags profile
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param payload body coachRequest true "Question, timezone and locale"
// @Success 200 {object} coachResponse
// @Failure 401,422,429,500,503 {object} middleware.ErrorEnvelope
// @Router /profile/coach/messages [post]
func (h *ProfileHandler) coachMessage(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16*1024)
	var input coachRequest
	if err := bindWorkoutJSON(c, &input); err != nil {
		invalid(c, "Expected a JSON question of at most 2000 characters")
		return
	}
	question := ""
	if input.Question != nil {
		question = strings.TrimSpace(*input.Question)
		if !utf8.ValidString(question) || utf8.RuneCountInString(question) < 1 || utf8.RuneCountInString(question) > 2000 {
			invalid(c, "question must contain 1–2000 characters after trimming")
			return
		}
	}
	timezone, locale := "UTC", "en"
	if input.Timezone != nil {
		timezone = *input.Timezone
	}
	if input.Locale != nil {
		locale = *input.Locale
	}
	loc, err := profile.Location(timezone)
	if err != nil {
		middleware.APIError(c, 422, "INVALID_TIMEZONE", "Unknown timezone", false)
		return
	}
	if !validLocale(locale) {
		invalid(c, "locale must be a language tag")
		return
	}
	if h.service.Coach == nil {
		middleware.APIError(c, 503, "AI_NOT_CONFIGURED", "AI coach is unavailable", false)
		return
	}
	uid, _ := middleware.UserID(c)
	snapshot, err := h.service.Snapshot(c.Request.Context(), uid, loc)
	if err != nil {
		profileError(c, err)
		return
	}
	answer, err := h.service.Ask(c.Request.Context(), uid, snapshot, question, locale)
	if err != nil {
		profileError(c, err)
		return
	}
	c.JSON(200, coachResponse{Answer: answer, DataRevision: snapshot.Revision})
}
