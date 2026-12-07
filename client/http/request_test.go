package http

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDefaultRequest(t *testing.T) {
}

// TestMultiRequestEncodeStream verifies the streaming multipart encoding: the
// body is produced through io.Pipe so file contents never sit fully in
// memory, and the produced body can be parsed back as a valid multipart form.
func TestMultiRequestEncodeStream(t *testing.T) {
	fileContent := strings.Repeat("f", 1024)

	t.Run("fields and files", func(t *testing.T) {
		r := &MultiRequest{
			Values: url.Values{"field": []string{"value"}},
			Files: map[string]*MultiFormFile{
				"file": {Name: "test.txt", Content: io.NopCloser(strings.NewReader(fileContent))},
			},
		}

		reader, err := r.Encode(nil)
		assert.Nil(t, err)

		ct := r.Header.Get("Content-Type")
		assert.Contains(t, ct, "multipart/form-data; boundary=")

		body, err := io.ReadAll(reader)
		assert.Nil(t, err)

		_, params, err := mime.ParseMediaType(ct)
		assert.Nil(t, err)
		form, err := multipart.NewReader(bytes.NewReader(body), params["boundary"]).ReadForm(1024 * 1024)
		assert.Nil(t, err)
		assert.Equal(t, "value", form.Value["field"][0])
		file, err := form.File["file"][0].Open()
		assert.Nil(t, err)
		got, err := io.ReadAll(file)
		assert.Nil(t, err)
		assert.Equal(t, fileContent, string(got))
	})

	t.Run("values only gets a well-formed closed body", func(t *testing.T) {
		// Regression: the old buffered implementation never closed the
		// multipart writer when there were no files, producing a broken body
		// without the terminating boundary.
		r := &MultiRequest{
			Values: url.Values{"field": []string{"value"}},
		}

		reader, err := r.Encode(nil)
		assert.Nil(t, err)
		assert.Contains(t, r.Header.Get("Content-Type"), "multipart/form-data; boundary=")

		body, err := io.ReadAll(reader)
		assert.Nil(t, err)

		_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		assert.Nil(t, err)
		form, err := multipart.NewReader(bytes.NewReader(body), params["boundary"]).ReadForm(1024 * 1024)
		assert.Nil(t, err)
		assert.Equal(t, "value", form.Value["field"][0])
	})
}

func TestMultiRequest_(t *testing.T) {
}
