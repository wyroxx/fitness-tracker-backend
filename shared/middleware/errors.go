package middleware

import "github.com/gin-gonic/gin"

type APIErrorDetail struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
	Retryable bool   `json:"retryable"`
}
type ErrorEnvelope struct {
	Error APIErrorDetail `json:"error"`
}

func APIError(c *gin.Context, status int, code, message string, retryable bool) {
	c.AbortWithStatusJSON(status, ErrorEnvelope{APIErrorDetail{code, message, c.GetString("request_id"), retryable}})
}
func unauthorized(c *gin.Context, message string) {
	if c.GetBool("structured_errors") {
		APIError(c, 401, "UNAUTHORIZED", message, false)
	} else {
		c.AbortWithStatusJSON(401, gin.H{"error": message})
	}
}
