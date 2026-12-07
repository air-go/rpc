package transport

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang/mock/gomock"
	"github.com/smartystreets/goconvey/convey"
	"github.com/spf13/cast"
	"github.com/stretchr/testify/assert"

	httpClient "github.com/air-go/rpc/client/http"
	"github.com/air-go/rpc/library/httputil/bodylog"
	"github.com/air-go/rpc/library/logger"
	"github.com/air-go/rpc/library/logger/zap"
	"github.com/air-go/rpc/library/servicer"
	"github.com/air-go/rpc/mock/tools/server"
	jsonCodec "github.com/why444216978/codec/json"
)

type testBeforeCheckPlugin struct {
	t *testing.T
}

var _ httpClient.BeforeRequestPlugin = (*testBeforeCheckPlugin)(nil)

func (*testBeforeCheckPlugin) Handle(ctx context.Context, req *http.Request) (context.Context, error) {
	return ctx, nil
}

func (*testBeforeCheckPlugin) Name() string {
	return "testBeforeCheckPlugin"
}

type testAfterCheckPlugin struct {
	t *testing.T
}

var _ httpClient.AfterRequestPlugin = (*testAfterCheckPlugin)(nil)

func (p *testAfterCheckPlugin) Handle(ctx context.Context, req *http.Request, resp *http.Response) (context.Context, error) {
	m := map[string]string{}
	logger.RangeFields(ctx, func(f logger.Field) {
		m[f.Key()] = cast.ToString(f.Value())
	})
	assert.Equal(p.t, "/test", m[logger.API])
	assert.Equal(p.t, "/test?data=data", m[logger.URI])
	assert.Equal(p.t, "GET", m[logger.Method])
	assert.Equal(p.t, "test", m[logger.ServiceName])
	return ctx, nil
}

func (*testAfterCheckPlugin) Name() string {
	return "testAfterCheckPlugin"
}

func TestDefaultRequest(t *testing.T) {
	convey.Convey("TestDefaultRequest", t, func() {
		convey.Convey("request is nil", func() {
			l := New()
			ctx := logger.InitFieldsContainer(context.Background())
			err := l.Send(ctx, nil, nil)
			assert.NotNil(t, err)
		})
		convey.Convey("response is nil", func() {
			l := New()
			req := &httpClient.DefaultRequest{
				ServiceName: "test",
				Path:        "/test",
				Method:      http.MethodGet,
				Header:      nil,
				Body:        map[string]interface{}{},
				Codec:       jsonCodec.JSONCodec{},
			}
			ctx := logger.InitFieldsContainer(context.Background())
			err := l.Send(ctx, req, nil)
			assert.NotNil(t, err)
		})
		convey.Convey("request codec is nil", func() {
			l := New()
			req := &httpClient.DefaultRequest{
				ServiceName: "test",
				Path:        "/test",
				Method:      http.MethodGet,
				Header:      nil,
				Body:        map[string]interface{}{},
			}
			resp := &httpClient.DataResponse{
				Body: new(map[string]interface{}),
			}
			ctx := logger.InitFieldsContainer(context.Background())
			err := l.Send(ctx, req, resp)
			assert.NotNil(t, err)
		})
		convey.Convey("success default request", func() {
			l := New(
				WithLogger(zap.StdLogger),
				WithBeforePlugins(&testBeforeCheckPlugin{t: t}),
				WithAfterPlugins(&testAfterCheckPlugin{t: t}),
			)

			ctx := logger.InitFieldsContainer(context.Background())

			logger.AddField(ctx, logger.Reflect(logger.ServiceName, "old_service_name"))

			// http mock
			respBody := map[string]string{"data": "data"}
			srv, err := server.NewHTTP(func(server *gin.Engine) {
				server.GET("/test", func(c *gin.Context) {
					c.JSON(http.StatusOK, respBody)
					c.Abort()
				})
			})
			assert.Nil(t, err)
			go func() {
				_ = srv.Start()
			}()
			time.Sleep(time.Second * 1)
			defer func() {
				_ = srv.Stop()
			}()

			addr, _ := net.ResolveTCPAddr("tcp", srv.Addr())
			node := servicer.NewNode(addr)

			// servicer mock
			ctl := gomock.NewController(t)
			defer ctl.Finish()
			s := servicer.NewMockServicer(ctl)
			s.EXPECT().Name().AnyTimes().Return("test")
			s.EXPECT().Pick(gomock.Any()).Times(1).Return(node, nil)
			// s.EXPECT().GetCaCrt().Times(1).Return([]byte(""))
			// s.EXPECT().GetClientPem().Times(1).Return([]byte(""))
			// s.EXPECT().GetClientKey().Times(1).Return([]byte(""))
			s.EXPECT().Done(gomock.Any(), gomock.Any(), gomock.Any()).Times(1).Return(nil)
			_ = servicer.SetServicer(s)

			req := &httpClient.DefaultRequest{
				ServiceName: "test",
				Path:        "/test",
				Query:       url.Values{"data": []string{"data"}},
				Method:      http.MethodGet,
				Header:      nil,
				Body:        map[string]string{},
				Codec:       jsonCodec.JSONCodec{},
			}
			resp := &httpClient.DataResponse{
				Body:  new(map[string]string),
				Codec: jsonCodec.JSONCodec{},
			}
			err = l.Send(ctx, req, resp)
			assert.Nil(t, err)
			assert.Equal(t, &respBody, resp.Body)
		})
	})
}

// captureLogger records the fields visible to the logger, so tests can assert
// the log fields added during Send on the forked fields container.
type captureLogger struct {
	fields map[string]interface{}
}

func newCaptureLogger() *captureLogger {
	return &captureLogger{fields: make(map[string]interface{})}
}

func (l *captureLogger) collect(ctx context.Context) {
	logger.RangeFields(ctx, func(f logger.Field) {
		l.fields[f.Key()] = f.Value()
	})
}

func (l *captureLogger) Debug(ctx context.Context, msg string, fields ...logger.Field) {}
func (l *captureLogger) Info(ctx context.Context, msg string, fields ...logger.Field) {
	l.collect(ctx)
}
func (l *captureLogger) Warn(ctx context.Context, msg string, fields ...logger.Field) { l.collect(ctx) }
func (l *captureLogger) Error(ctx context.Context, msg string, fields ...logger.Field) {
	l.collect(ctx)
}
func (l *captureLogger) DPanic(ctx context.Context, msg string, fields ...logger.Field) {
	l.collect(ctx)
}
func (l *captureLogger) Panic(ctx context.Context, msg string, fields ...logger.Field) {}
func (l *captureLogger) Fatal(ctx context.Context, msg string, fields ...logger.Field) {}
func (l *captureLogger) GetLevel() logger.Level                                        { return logger.InfoLevel }
func (l *captureLogger) Close() error                                                  { return nil }

func mockServicer(t *testing.T, addr string, pickTimes int) {
	ctl := gomock.NewController(t)
	node, _ := net.ResolveTCPAddr("tcp", addr)
	s := servicer.NewMockServicer(ctl)
	s.EXPECT().Name().AnyTimes().Return("test")
	s.EXPECT().Pick(gomock.Any()).Times(pickTimes).Return(servicer.NewNode(node), nil)
	s.EXPECT().Done(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes().Return(nil)
	// The servicer registry is global, overwrite and clean up so tests do not
	// interfere with each other.
	servicer.UpdateServicer(s)
	t.Cleanup(func() { servicer.DelServicer(s) })
}

// startTestServer registers GET /test and returns the server address.
func startTestServer(t *testing.T, handler func(*gin.Context)) (addr string, stop func()) {
	srv, err := server.NewHTTP(func(server *gin.Engine) {
		server.GET("/test", handler)
	})
	assert.Nil(t, err)
	go func() {
		_ = srv.Start()
	}()
	time.Sleep(time.Second)
	return srv.Addr(), func() { _ = srv.Stop() }
}

func TestClientCache(t *testing.T) {
	convey.Convey("clients are cached per service name", t, func() {
		l := New()

		addr, stop := startTestServer(t, func(c *gin.Context) {
			c.JSON(http.StatusOK, map[string]string{"data": "data"})
			c.Abort()
		})
		defer stop()

		mockServicer(t, addr, 2)

		req := &httpClient.DefaultRequest{
			ServiceName: "test",
			Path:        "/test",
			Method:      http.MethodGet,
			Body:        map[string]string{},
			Codec:       jsonCodec.JSONCodec{},
		}
		resp := &httpClient.DataResponse{
			Body:  new(map[string]string),
			Codec: jsonCodec.JSONCodec{},
		}

		ctx := logger.InitFieldsContainer(context.Background())
		assert.Nil(t, l.Send(ctx, req, resp))
		first := l.clients["test"]
		assert.NotNil(t, first)

		assert.Nil(t, l.Send(ctx, req, resp))
		assert.Same(t, first, l.clients["test"])
	})
}

func TestLogBody(t *testing.T) {
	newReq := func() *httpClient.DefaultRequest {
		return &httpClient.DefaultRequest{
			ServiceName: "test",
			Path:        "/test",
			Query:       url.Values{"data": []string{"data"}},
			Method:      http.MethodGet,
			Body:        map[string]string{},
			Codec:       jsonCodec.JSONCodec{},
		}
	}
	newResp := func() *httpClient.DataResponse {
		return &httpClient.DataResponse{
			Body:  new(map[string]string),
			Codec: jsonCodec.JSONCodec{},
		}
	}

	// http mock, response body is larger than the log limit
	respBody := map[string]string{"data": "01234567890123456789"}
	addr, stop := startTestServer(t, func(c *gin.Context) {
		c.JSON(http.StatusOK, respBody)
		c.Abort()
	})
	defer stop()

	mockServicer(t, addr, 2)

	convey.Convey("body logging enabled and truncated", t, func() {
		l := New(WithLogger(newCaptureLogger()), WithLogBody(8))

		ctx := logger.InitFieldsContainer(context.Background())
		resp := newResp()
		assert.Nil(t, l.Send(ctx, newReq(), resp))
		assert.Equal(t, &respBody, resp.Body)

		cl := l.logger.(*captureLogger)
		// The GET request body is the encoded empty object "{}".
		reqField, ok := cl.fields[logger.Request].(bodylog.Sample)
		assert.True(t, ok)
		assert.Equal(t, "{}", reqField.Content)
		assert.False(t, reqField.Truncated)

		respField, ok := cl.fields[logger.Response].(bodylog.Sample)
		assert.True(t, ok)
		assert.Len(t, respField.Content, 8)
		assert.True(t, respField.Truncated)
	})

	convey.Convey("body logging disabled by default", t, func() {
		l := New(WithLogger(newCaptureLogger()))

		ctx := logger.InitFieldsContainer(context.Background())
		resp := newResp()
		assert.Nil(t, l.Send(ctx, newReq(), resp))
		assert.Equal(t, &respBody, resp.Body)

		cl := l.logger.(*captureLogger)
		_, hasReq := cl.fields[logger.Request]
		assert.False(t, hasReq)
		_, hasResp := cl.fields[logger.Response]
		assert.False(t, hasResp)
	})
}
