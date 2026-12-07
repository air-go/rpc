package http

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/why444216978/codec"
	"github.com/why444216978/go-util/assert"
)

type Response interface {
	HandleResponse(ctx context.Context) (err error)
	SetResponse(rsp *http.Response)
	GetResponse() *http.Response
	GetBody() interface{}
}

type DataResponse struct {
	response *http.Response
	Body     interface{}
	Codec    codec.Codec

	// KeepRawBody keeps the raw response body readable via GetResponse().Body
	// after HandleResponse. Disabled by default to avoid holding the body in
	// memory; the raw bytes stay available through RawBody() either way for
	// body logging.
	KeepRawBody bool

	raw []byte
}

func (resp *DataResponse) SetResponse(rsp *http.Response) {
	resp.response = rsp
}

func (resp *DataResponse) HandleResponse(ctx context.Context) (err error) {
	if assert.IsNil(resp.Codec) {
		return errors.New("DataResponse codec is nil")
	}

	rsp := resp.GetResponse()
	bb, err := io.ReadAll(rsp.Body)
	if err != nil {
		return err
	}
	_ = rsp.Body.Close()

	resp.raw = bb

	if resp.KeepRawBody {
		resp.response.Body = io.NopCloser(bytes.NewReader(bb))
	}

	if resp.Body != nil {
		err = resp.Codec.Decode(bytes.NewReader(bb), &resp.Body)
	}

	return
}

func (resp *DataResponse) GetResponse() *http.Response {
	return resp.response
}

func (resp *DataResponse) GetBody() interface{} {
	return resp.Body
}

// RawBody returns the raw response bytes read by HandleResponse. It is nil
// before HandleResponse is called.
func (resp *DataResponse) RawBody() []byte {
	return resp.raw
}
