package bodylog

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSampleBytes(t *testing.T) {
	t.Run("disabled when maxBytes <= 0", func(t *testing.T) {
		assert.Equal(t, Sample{}, SampleBytes([]byte("data"), "application/json", 0))
	})

	t.Run("within limit", func(t *testing.T) {
		s := SampleBytes([]byte(`{"a":1}`), "application/json", 100)
		assert.Equal(t, `{"a":1}`, s.Content)
		assert.False(t, s.Truncated)
		assert.False(t, s.Binary)
	})

	t.Run("truncated", func(t *testing.T) {
		body := strings.Repeat("a", 100)
		s := SampleBytes([]byte(body), "application/json", 10)
		assert.Equal(t, strings.Repeat("a", 10), s.Content)
		assert.True(t, s.Truncated)
	})

	t.Run("exactly at limit is not truncated", func(t *testing.T) {
		body := strings.Repeat("a", 10)
		s := SampleBytes([]byte(body), "application/json", 10)
		assert.Equal(t, body, s.Content)
		assert.False(t, s.Truncated)
	})

	t.Run("binary content type", func(t *testing.T) {
		s := SampleBytes([]byte("some bytes"), "application/octet-stream", 10)
		assert.True(t, s.Binary)
		assert.Empty(t, s.Content)
	})

	t.Run("binary content type with charset parameter", func(t *testing.T) {
		s := SampleBytes([]byte("data"), "multipart/form-data; boundary=xxx", 10)
		assert.True(t, s.Binary)
	})

	t.Run("sniffed binary by NUL byte", func(t *testing.T) {
		s := SampleBytes([]byte{'a', 0, 'b'}, "application/json", 10)
		assert.True(t, s.Binary)
		assert.Empty(t, s.Content)
	})

	t.Run("sniffed binary by invalid utf8", func(t *testing.T) {
		s := SampleBytes([]byte{0xff, 0xfe, 0xfd}, "application/json", 10)
		assert.True(t, s.Binary)
	})

	t.Run("image content type", func(t *testing.T) {
		s := SampleBytes([]byte("png"), "image/png", 10)
		assert.True(t, s.Binary)
	})
}

func TestReadHead(t *testing.T) {
	t.Run("disabled", func(t *testing.T) {
		head, truncated, err := ReadHead(strings.NewReader("data"), 0)
		assert.Nil(t, head)
		assert.False(t, truncated)
		assert.Nil(t, err)
	})

	t.Run("shorter than limit", func(t *testing.T) {
		head, truncated, err := ReadHead(strings.NewReader("data"), 10)
		assert.Nil(t, err)
		assert.Equal(t, []byte("data"), head)
		assert.False(t, truncated)
	})

	t.Run("longer than limit", func(t *testing.T) {
		// All read bytes are returned so the caller can restore the body,
		// truncation to maxBytes is done by SampleBytes.
		read, truncated, err := ReadHead(strings.NewReader(strings.Repeat("b", 20)), 10)
		assert.Nil(t, err)
		assert.Len(t, read, 11)
		assert.True(t, truncated)
	})

	t.Run("empty body", func(t *testing.T) {
		head, truncated, err := ReadHead(strings.NewReader(""), 10)
		assert.Nil(t, err)
		assert.Empty(t, head)
		assert.False(t, truncated)
	})
}
