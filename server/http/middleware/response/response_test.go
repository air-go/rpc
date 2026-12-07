package response

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"

	lc "github.com/air-go/rpc/library/context"
	"github.com/air-go/rpc/library/httputil/bodylog"
	"github.com/air-go/rpc/library/logger"
)

// runRequest starts a gin engine whose first middleware initializes the
// fields container and captures the fields after the whole chain finished
// (the first registered middleware runs last after c.Next).
func runRequest(opts []Option, respBody func(c *gin.Context)) (fields map[string]interface{}, captured string, status int) {
	fields = map[string]interface{}{}

	r := gin.New()
	r.Use(func(c *gin.Context) {
		ctx := logger.InitFieldsContainer(c.Request.Context())
		c.Request = c.Request.WithContext(ctx)
		c.Next()
		logger.RangeFields(c.Request.Context(), func(f logger.Field) {
			fields[f.Key()] = f.Value()
		})
		rw := lc.ValueResponseWriter(c.Request.Context())
		if bw, ok := rw.(*BodyWriter); ok {
			captured = bw.Body.String()
		}
	})
	r.Use(ResponseMiddleware(opts...))
	r.GET("/test", func(c *gin.Context) {
		respBody(c)
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	r.ServeHTTP(w, req)
	status = w.Code
	return
}

func TestResponseMiddleware(t *testing.T) {
	respBody := `{"errno":0,"toast":"success","errmsg":"success","data":"` + strings.Repeat("a", 8000) + `"}`

	writeJSON := func(c *gin.Context) {
		c.Data(http.StatusOK, "application/json; charset=utf-8", []byte(respBody))
		c.Abort()
	}

	t.Run("body logging disabled by default, head is still captured", func(t *testing.T) {
		fields, captured, status := runRequest(nil, writeJSON)
		assert.Equal(t, http.StatusOK, status)

		_, hasResp := fields[logger.Response]
		assert.False(t, hasResp)

		// Envelope-head consumers (prometheus errno label) keep working.
		assert.True(t, strings.HasPrefix(captured, `{"errno":0`))
		assert.LessOrEqual(t, len(captured), captureLimit)
	})

	t.Run("body logging enabled and truncated to the limit", func(t *testing.T) {
		const limit = 16
		fields, captured, _ := runRequest([]Option{WithLogBody(limit)}, writeJSON)

		s, ok := fields[logger.Response].(bodylog.Sample)
		assert.True(t, ok)
		assert.Len(t, s.Content, limit)
		assert.True(t, s.Truncated)
		assert.False(t, s.Binary)

		// The real writer always received the whole body.
		assert.Equal(t, respBody[:captureLimit], captured)
	})

	t.Run("binary content is not logged", func(t *testing.T) {
		binaryBody := append([]byte{0x00, 0x01}, []byte(strings.Repeat("a", 100))...)
		fields, _, _ := runRequest([]Option{WithLogBody(64)}, func(c *gin.Context) {
			c.Data(http.StatusOK, "application/octet-stream", binaryBody)
			c.Abort()
		})

		s, ok := fields[logger.Response].(bodylog.Sample)
		assert.True(t, ok)
		assert.True(t, s.Binary)
		assert.Empty(t, s.Content)
	})

	t.Run("empty body does not inject the writer into context", func(t *testing.T) {
		fields, captured, _ := runRequest(nil, func(c *gin.Context) {
			c.Status(http.StatusNoContent)
			c.Abort()
		})
		assert.Empty(t, captured)
		_, hasResp := fields[logger.Response]
		assert.False(t, hasResp)
	})
}

func TestBodyWriterWrite(t *testing.T) {
	newWriter := func(maxBytes int) *BodyWriter {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		return &BodyWriter{Body: bytes.NewBuffer(nil), ResponseWriter: c.Writer, maxBytes: maxBytes}
	}

	t.Run("keeps only the head in memory", func(t *testing.T) {
		bw := newWriter(10)
		n, err := bw.Write([]byte(strings.Repeat("b", 100)))
		assert.Nil(t, err)
		assert.Equal(t, 100, n) // real writer received everything
		assert.Len(t, bw.Body.Bytes(), 10)
	})

	t.Run("smaller than limit", func(t *testing.T) {
		bw := newWriter(100)
		_, err := bw.Write([]byte("data"))
		assert.Nil(t, err)
		assert.Equal(t, []byte("data"), bw.Body.Bytes())
	})
}
