package log

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"

	"github.com/air-go/rpc/library/httputil/bodylog"
	"github.com/air-go/rpc/library/logger"
	"github.com/air-go/rpc/library/logger/nop"
)

// runRequest initializes the fields container in the first middleware and
// captures the fields after the whole chain finished.
func runRequest(opts []Option, body string, handler func(c *gin.Context)) (fields map[string]interface{}, handlerBody string) {
	fields = map[string]interface{}{}

	r := gin.New()
	r.Use(func(c *gin.Context) {
		ctx := logger.InitFieldsContainer(c.Request.Context())
		c.Request = c.Request.WithContext(ctx)
		c.Next()
		logger.RangeFields(c.Request.Context(), func(f logger.Field) {
			fields[f.Key()] = f.Value()
		})
	})
	r.Use(LoggerMiddleware(nop.Logger, opts...))
	r.POST("/test", func(c *gin.Context) {
		bb, _ := io.ReadAll(c.Request.Body)
		handlerBody = string(bb)
		handler(c)
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/test", strings.NewReader(body))
	r.ServeHTTP(w, req)
	return
}

func TestLoggerMiddleware(t *testing.T) {
	reqBody := strings.Repeat("a", 100)

	t.Run("request body is not read by default", func(t *testing.T) {
		fields, handlerBody := runRequest(nil, reqBody, func(c *gin.Context) {})

		_, hasReq := fields[logger.Request]
		assert.False(t, hasReq)

		// The handler still received the whole body.
		assert.Equal(t, reqBody, handlerBody)
	})

	t.Run("request body logged truncated and restored for the handler", func(t *testing.T) {
		const limit = 4
		fields, handlerBody := runRequest([]Option{WithLogBody(limit)}, reqBody, func(c *gin.Context) {})

		s, ok := fields[logger.Request].(bodylog.Sample)
		assert.True(t, ok)
		assert.Len(t, s.Content, limit)
		assert.True(t, s.Truncated)
		assert.False(t, s.Binary)

		assert.Equal(t, reqBody, handlerBody)
	})

	t.Run("binary request body is not logged", func(t *testing.T) {
		binaryBody := string([]byte{0x00, 0x01, 0x02}) + strings.Repeat("a", 50)
		fields, handlerBody := runRequest([]Option{WithLogBody(16)}, binaryBody, func(c *gin.Context) {})

		s, ok := fields[logger.Request].(bodylog.Sample)
		assert.True(t, ok)
		assert.True(t, s.Binary)
		assert.Empty(t, s.Content)

		assert.Equal(t, binaryBody, handlerBody)
	})

	t.Run("response and cost fields are added after the request", func(t *testing.T) {
		fields, _ := runRequest(nil, reqBody, func(c *gin.Context) {
			c.JSON(http.StatusOK, map[string]string{"errno": "0"})
		})

		assert.Contains(t, fields, logger.Status)
		assert.Contains(t, fields, logger.Cost)
		assert.Contains(t, fields, logger.LogID)
		assert.Contains(t, fields, logger.TraceID)
	})
}
