package log

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	"github.com/why444216978/go-util/sys"

	"github.com/air-go/rpc/library/app"
	lc "github.com/air-go/rpc/library/context"
	"github.com/air-go/rpc/library/httputil/bodylog"
	"github.com/air-go/rpc/library/logger"
)

type Option func(*options)

type options struct {
	bodyLogMaxBytes int
}

// WithLogBody enables request body logging truncated to maxBytes. By default
// the request body is neither read nor logged.
func WithLogBody(maxBytes int) Option {
	return func(o *options) { o.bodyLogMaxBytes = maxBytes }
}

func LoggerMiddleware(l logger.Logger, opts ...Option) gin.HandlerFunc {
	o := &options{}
	for _, opt := range opts {
		opt(o)
	}

	return func(c *gin.Context) {
		ctx := logger.InitFieldsContainer(c.Request.Context())

		start := time.Now()

		serverIP, _ := sys.LocalIP()

		logID := logger.ExtractLogID(c.Request)
		ctx = lc.WithLogID(ctx, logID)

		fields := []logger.Field{
			logger.Reflect(logger.LogID, logID),
			logger.Reflect(logger.TraceID, lc.ValueTraceID(ctx)),
			logger.Reflect(logger.RequestHeader, c.Request.Header),
			logger.Reflect(logger.Method, c.Request.Method),
			logger.Reflect(logger.Response, make(map[string]interface{})),
			logger.Reflect(logger.ClientIP, c.ClientIP()),
			logger.Reflect(logger.ClientPort, 0),
			logger.Reflect(logger.ServerIP, serverIP),
			logger.Reflect(logger.ServerPort, app.Port()),
			logger.Reflect(logger.API, c.Request.URL.Path),
			logger.Reflect(logger.URI, c.Request.RequestURI),
		}

		// The request body is only read and logged when body logging is
		// explicitly enabled, and always truncated.
		if o.bodyLogMaxBytes > 0 && c.Request.Body != nil {
			if s, ok := sampleRequestBody(c.Request, o.bodyLogMaxBytes); ok {
				fields = append(fields, logger.Reflect(logger.Request, s))
			}
		}

		// Next之前这里需要写入ctx，否则会丢失log、断开trace
		logger.AddField(ctx, fields...)
		c.Request = c.Request.WithContext(ctx)

		var doneFlag int32
		done := make(chan struct{}, 1)
		defer func() {
			done <- struct{}{}
			atomic.StoreInt32(&doneFlag, 1)

			ctx := c.Request.Context()

			logger.AddField(ctx,
				logger.Reflect(logger.Status, c.Writer.Status()),
				logger.Reflect(logger.Cost, time.Since(start).Milliseconds()))

			c.Request = c.Request.WithContext(ctx)

			l.Info(ctx, "request info")
		}()

		go func() {
			select {
			case <-done:
			case <-ctx.Done():
				if atomic.LoadInt32(&doneFlag) == 1 {
					return
				}

				status := 499
				err := ctx.Err()

				if errors.Is(err, context.DeadlineExceeded) {
					status = http.StatusGatewayTimeout
				}

				logger.AddField(ctx,
					logger.Reflect(logger.Status, status),
					logger.Reflect(logger.Cost, time.Since(start).Milliseconds()),
				)

				if err == nil {
					l.Warn(ctx, "client context Done")
				} else {
					l.Warn(ctx, err.Error())
				}
			}
		}()

		c.Next()
	}
}

// sampleRequestBody reads a truncated head of the request body for logging
// and writes the consumed bytes back so the handler can read the whole body.
func sampleRequestBody(req *http.Request, maxBytes int) (bodylog.Sample, bool) {
	head, truncated, err := bodylog.ReadHead(req.Body, maxBytes)
	if err != nil {
		return bodylog.Sample{}, false
	}

	req.Body = io.NopCloser(io.MultiReader(bytes.NewReader(head), req.Body))

	s := bodylog.SampleBytes(head, req.Header.Get("Content-Type"), maxBytes)
	s.Truncated = truncated
	return s, true
}
