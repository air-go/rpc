package transport

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/pkg/errors"
	"github.com/why444216978/go-util/assert"

	client "github.com/air-go/rpc/client/http"
	"github.com/air-go/rpc/library/app"
	"github.com/air-go/rpc/library/httputil/bodylog"
	"github.com/air-go/rpc/library/logger"
	"github.com/air-go/rpc/library/servicer"
)

type RPC struct {
	logger        logger.Logger
	beforePlugins []client.BeforeRequestPlugin
	afterPlugins  []client.AfterRequestPlugin

	// clients are cached per service name so that connection pools, TLS
	// handshakes and certificate parsing are reused across requests instead
	// of being rebuilt on every Send.
	clientsMtx sync.RWMutex
	clients    map[string]*http.Client

	maxConnsPerHost     int
	maxIdleConnsPerHost int

	// bodyLogMaxBytes controls request and response body logging:
	// <= 0 (default) disables body logging, > 0 logs bodies truncated to
	// maxBytes via bodylog.
	bodyLogMaxBytes int
}

var _ client.Client = (*RPC)(nil)

type Option func(r *RPC)

func WithLogger(logger logger.Logger) Option {
	return func(r *RPC) { r.logger = logger }
}

func WithBeforePlugins(plugins ...client.BeforeRequestPlugin) Option {
	return func(r *RPC) { r.beforePlugins = plugins }
}

func WithAfterPlugins(plugins ...client.AfterRequestPlugin) Option {
	return func(r *RPC) { r.afterPlugins = plugins }
}

// WithLogBody enables request and response body logging truncated to
// maxBytes. By default body logging is disabled.
func WithLogBody(maxBytes int) Option {
	return func(r *RPC) { r.bodyLogMaxBytes = maxBytes }
}

// WithMaxConnsPerHost sets MaxConnsPerHost of cached transports.
func WithMaxConnsPerHost(n int) Option {
	return func(r *RPC) { r.maxConnsPerHost = n }
}

// WithMaxIdleConnsPerHost sets MaxIdleConnsPerHost of cached transports.
func WithMaxIdleConnsPerHost(n int) Option {
	return func(r *RPC) { r.maxIdleConnsPerHost = n }
}

func New(opts ...Option) *RPC {
	r := &RPC{
		clients:             make(map[string]*http.Client),
		maxConnsPerHost:     30,
		maxIdleConnsPerHost: 30,
	}
	for _, o := range opts {
		o(r)
	}

	return r
}

// CloseIdleConnections closes idle connections of all cached clients, for
// graceful shutdown.
func (r *RPC) CloseIdleConnections() {
	r.clientsMtx.RLock()
	defer r.clientsMtx.RUnlock()

	for _, cli := range r.clients {
		cli.CloseIdleConnections()
	}
}

func (r *RPC) Send(ctx context.Context, request client.Request, response client.Response) (err error) {
	if err = r.beforeCheck(ctx, request, response); err != nil {
		return
	}

	if assert.IsNil(request) {
		return errors.Errorf("request is nil")
	}

	if assert.IsNil(response) {
		return errors.Errorf("response is nil")
	}

	ctx = logger.ForkContextOnlyMeta(ctx)

	serviceName := request.GetServiceName()

	logger.AddField(ctx,
		logger.Reflect(logger.ServiceName, serviceName),
		logger.Reflect(logger.Method, request.GetMethod()),
		logger.Reflect(logger.ClientIP, app.LocalIP()),
		logger.Reflect(logger.ClientPort, app.Port()),
		logger.Reflect(logger.API, request.GetPath()))

	defer func() {
		if assert.IsNil(r.logger) {
			return
		}

		if err != nil {
			r.logger.Error(ctx, err.Error())
			return
		}
		r.logger.Info(ctx, "rpc success")
	}()

	// get servicer
	service, ok := servicer.GetServicer(serviceName)
	if !ok {
		err = errors.Errorf("get [%s] servicer is nil", serviceName)
		return
	}

	// construct client
	cli, node, err := r.getClient(ctx, serviceName, service)
	if err != nil {
		return
	}

	host, port, err := net.SplitHostPort(node.Addr().String())
	if err != nil {
		err = errors.Wrapf(err, "servicer [%s] SplitHostPort fail", serviceName)
	}
	logger.AddField(ctx,
		logger.Reflect(logger.ServerIP, host),
		logger.Reflect(logger.ServerPort, port))

	if assert.IsNil(node) {
		err = errors.New("node nil")
		return
	}

	// build url
	uu, err := r.buildURL(request, host, port)
	if err != nil {
		return
	}

	uri := r.formatURI(ctx, uu)
	logger.AddField(ctx, logger.Reflect(logger.URI, uri))

	// build http request
	req, err := r.buildRequest(ctx, request, uu)
	if err != nil {
		return
	}

	r.logRequestBody(ctx, req)

	_, err = r.send(ctx, cli, service, node, req, response)

	return
}

func (r *RPC) beforeCheck(ctx context.Context, request client.Request, response client.Response) error {
	if assert.IsNil(request) {
		return errors.New("request is nil")
	}

	if assert.IsNil(request.GetCodec()) {
		return errors.New("request codec is nil")
	}

	if assert.IsNil(response) {
		return errors.New("response is nil")
	}

	return nil
}

func (r *RPC) formatURI(ctx context.Context, uu *url.URL) string {
	if uu.RawQuery == "" {
		return uu.Path
	}
	return fmt.Sprintf("%s?%s", uu.Path, uu.RawQuery)
}

func (r *RPC) buildURL(request client.Request, host, port string) (u *url.URL, err error) {
	u = &url.URL{
		Scheme:   "http",
		Host:     fmt.Sprintf("%s:%s", host, port),
		Path:     request.GetPath(),
		RawQuery: request.GetQuery().Encode(),
	}

	return
}

func (r *RPC) buildRequest(ctx context.Context, request client.Request, uu *url.URL) (req *http.Request, err error) {
	encode := request.GetCodec()
	if assert.IsNil(encode) {
		err = errors.New("request.Codec is nil")
		return
	}

	if assert.IsNil(request.GetHeader()) {
		request.SetHeader(http.Header{})
	}

	var body io.Reader
	switch r := request.(type) {
	case *client.DefaultRequest:
		if body, err = encode.Encode(r.GetBody()); err != nil {
			return
		}
	case *client.MultiRequest:
		if body, err = encode.Encode(nil); err != nil {
			return
		}
	default:
		err = errors.New("build Request type err")
		return
	}

	if req, err = http.NewRequestWithContext(ctx, request.GetMethod(), uu.String(), body); err != nil {
		return
	}

	// multi encode will set header
	// so set http.Request header must after encode
	req.Header = request.GetHeader()

	return
}

// logRequestBody samples the encoded request body for logging. The consumed
// bytes are written back so the request is sent as usual.
func (r *RPC) logRequestBody(ctx context.Context, req *http.Request) {
	if r.bodyLogMaxBytes <= 0 || req.Body == nil {
		return
	}

	head, truncated, err := bodylog.ReadHead(req.Body, r.bodyLogMaxBytes)
	if err != nil {
		return
	}

	req.Body = io.NopCloser(io.MultiReader(bytes.NewReader(head), req.Body))

	s := bodylog.SampleBytes(head, req.Header.Get("Content-Type"), r.bodyLogMaxBytes)
	s.Truncated = truncated
	logger.AddField(ctx, logger.Reflect(logger.Request, s))
}

func (r *RPC) beforeSend(ctx context.Context, req *http.Request) (err error) {
	// check context cancel
	if err = ctx.Err(); err != nil {
		return
	}

	// before plugins
	var errH error
	for _, p := range r.beforePlugins {
		ctx, errH = p.Handle(ctx, req)
		if errH != nil && !assert.IsNil(r.logger) {
			r.logger.Warn(ctx, p.Name(), logger.Error(errH))
		}
	}

	return
}

func (r *RPC) send(ctx context.Context, cli *http.Client, service servicer.Servicer, node servicer.Node,
	req *http.Request, response client.Response,
) (resp *http.Response, err error) {
	defer func() {
		// Ensure plugin fields are written to the log.
		logger.AddField(ctx, logger.Reflect(logger.RequestHeader, req.Header))
	}()

	if err = r.beforeSend(ctx, req); err != nil {
		return
	}

	start := time.Now()
	resp, err = cli.Do(req)

	response.SetResponse(resp)
	logger.AddField(ctx, logger.Reflect(logger.Cost, time.Since(start).Milliseconds()))
	_ = service.Done(ctx, node, err)
	_ = r.afterSend(ctx, req, resp)

	if err != nil {
		// The request failed: release the body to avoid leaking the connection.
		drainAndCloseBody(resp)
		return
	}

	logger.AddField(ctx, logger.Reflect(logger.ResponseHeader, resp.Header))
	logger.AddField(ctx, logger.Reflect(logger.Status, resp.StatusCode))

	if resp.StatusCode != http.StatusOK {
		err = fmt.Errorf("http code is %d", resp.StatusCode)
		// Drain a small part so the connection can be reused, then close.
		drainAndCloseBody(resp)
		return
	}

	err = response.HandleResponse(ctx)

	r.logResponseBody(ctx, response, resp)

	// HandleResponse reads the whole body and closes it, but make sure it is
	// released even when reading or decoding failed halfway.
	if err != nil {
		drainAndCloseBody(resp)
	}

	return
}

// logResponseBody samples the response body for logging when body logging is
// enabled. DataResponse raw bytes are truncated; custom Response
// implementations fall back to logging the decoded body as-is.
func (r *RPC) logResponseBody(ctx context.Context, response client.Response, resp *http.Response) {
	if r.bodyLogMaxBytes <= 0 || resp == nil {
		return
	}

	if dr, ok := response.(*client.DataResponse); ok {
		s := bodylog.SampleBytes(dr.RawBody(), resp.Header.Get("Content-Type"), r.bodyLogMaxBytes)
		logger.AddField(ctx, logger.Reflect(logger.Response, s))
		return
	}

	logger.AddField(ctx, logger.Reflect(logger.Response, response.GetBody()))
}

// drainAndCloseBody discards a bounded amount of the remaining body and
// closes it, so the underlying connection can go back to the pool.
func drainAndCloseBody(resp *http.Response) {
	if resp == nil || resp.Body == nil {
		return
	}

	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, bodylog.DefaultMaxBytes))
	_ = resp.Body.Close()
}

func (r *RPC) afterSend(ctx context.Context, req *http.Request, resp *http.Response) (err error) {
	// after plugins
	var errH error
	for _, p := range r.afterPlugins {
		ctx, errH = p.Handle(ctx, req, resp)
		if errH != nil && !assert.IsNil(r.logger) {
			r.logger.Warn(ctx, p.Name(), logger.Error(errH))
		}
	}

	return
}

func (r *RPC) getClient(ctx context.Context, serviceName string, service servicer.Servicer) (client *http.Client, node servicer.Node, err error) {
	node, err = service.Pick(ctx)
	if err != nil {
		return
	}

	r.clientsMtx.RLock()
	cli, ok := r.clients[serviceName]
	r.clientsMtx.RUnlock()
	if ok {
		client = cli
		return
	}

	r.clientsMtx.Lock()
	defer r.clientsMtx.Unlock()

	// Double check, another request may have built the client meanwhile.
	if cli, ok = r.clients[serviceName]; ok {
		client = cli
		return
	}

	cli = &http.Client{Transport: newTransport(serviceName, service, r.maxConnsPerHost, r.maxIdleConnsPerHost)}
	r.clients[serviceName] = cli

	client = cli
	return
}

// newTransport builds a transport whose connection pool lives for the whole
// service lifetime. TLS certificates are parsed once instead of on every
// dial, and connections are dialed by the address of the picked node carried
// by the request URL.
func newTransport(serviceName string, service servicer.Servicer, maxConnsPerHost, maxIdleConnsPerHost int) *http.Transport {
	var (
		tlsOnce sync.Once
		tlsPool *x509.CertPool
		tlsCrt  tls.Certificate
		tlsErr  error
	)

	return &http.Transport{
		MaxIdleConnsPerHost: maxIdleConnsPerHost,
		MaxConnsPerHost:     maxConnsPerHost,
		IdleConnTimeout:     time.Minute,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return (&net.Dialer{
				Timeout:   30 * time.Second,
				KeepAlive: 60 * time.Second,
			}).DialContext(ctx, network, addr)
		},
		DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			tlsOnce.Do(func() {
				pool := x509.NewCertPool()
				pool.AppendCertsFromPEM(service.GetCaCrt())
				cliCrt, err := tls.X509KeyPair(service.GetClientPem(), service.GetClientKey())
				if err != nil {
					tlsErr = errors.New("client pem error " + err.Error())
					return
				}
				tlsPool, tlsCrt = pool, cliCrt
			})
			if tlsErr != nil {
				return nil, tlsErr
			}

			conn, err := (&net.Dialer{
				Timeout:   30 * time.Second,
				KeepAlive: 60 * time.Second,
			}).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}

			return tls.Client(conn, &tls.Config{
				RootCAs:      tlsPool,
				Certificates: []tls.Certificate{tlsCrt},
				ServerName:   serviceName,
			}), nil
		},
	}
}
