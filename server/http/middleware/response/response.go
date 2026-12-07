package response

import (
	"bytes"

	"github.com/gin-gonic/gin"

	lc "github.com/air-go/rpc/library/context"
	"github.com/air-go/rpc/library/httputil/bodylog"
	"github.com/air-go/rpc/library/logger"
)

// captureLimit is the body size kept by BodyWriter when body logging is
// disabled. It only serves consumers that inspect the response envelope head,
// such as the prometheus errno label (errno is the first field of the
// standard response).
const captureLimit = bodylog.DefaultMaxBytes

type Option func(*options)

type options struct {
	bodyLogMaxBytes int
}

// WithLogBody enables response body logging truncated to maxBytes. By default
// body logging is disabled: the body is only captured up to captureLimit
// bytes and never written to log fields.
func WithLogBody(maxBytes int) Option {
	return func(o *options) { o.bodyLogMaxBytes = maxBytes }
}

// BodyWriter inherit the ResponseWriter of Gin and add the body field to expose the response
type BodyWriter struct {
	gin.ResponseWriter
	Body *bytes.Buffer

	maxBytes int
}

// Write for writing responses body
func (w BodyWriter) Write(b []byte) (int, error) {
	// Only keep the head of the body in memory, the real writer always
	// receives everything.
	if remain := w.maxBytes - w.Body.Len(); remain > 0 {
		if len(b) <= remain {
			w.Body.Write(b)
		} else {
			w.Body.Write(b[:remain])
		}
	}
	return w.ResponseWriter.Write(b)
}

// ResponseMiddleware return a gin.HandlerFunc.
// The code after next takes effect in the reverse order.
// So must register this middleware before use BodyWriter.
func ResponseMiddleware(opts ...Option) gin.HandlerFunc {
	o := &options{}
	for _, opt := range opts {
		opt(o)
	}

	return func(c *gin.Context) {
		// The capture limit is at least captureLimit so envelope-head
		// consumers keep working; log content is truncated to bodyLogMaxBytes.
		limit := captureLimit
		if o.bodyLogMaxBytes > limit {
			limit = o.bodyLogMaxBytes
		}

		bw := &BodyWriter{Body: bytes.NewBuffer(nil), ResponseWriter: c.Writer, maxBytes: limit}
		c.Writer = bw

		c.Next()

		if bw.Body.Len() == 0 {
			return
		}

		ctx := logger.InitFieldsContainer(c.Request.Context())
		ctx = lc.WithResponseWriter(ctx, bw)
		c.Request = c.Request.WithContext(ctx)

		if o.bodyLogMaxBytes <= 0 {
			return
		}

		s := bodylog.SampleBytes(bw.Body.Bytes(), c.Writer.Header().Get("Content-Type"), o.bodyLogMaxBytes)
		logger.AddField(ctx, logger.Reflect(logger.Response, s))
	}
}
