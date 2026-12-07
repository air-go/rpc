// Package bodylog provides size-bounded body sampling for logging and tracing.
//
// All body logging paths (server middleware and client transport) must go
// through this package so that request/response bodies never stay unbounded
// in memory: samples are truncated to maxBytes and binary content is
// replaced by metadata only.
package bodylog

import (
	"bytes"
	"io"
	"strings"
	"unicode/utf8"
)

// DefaultMaxBytes is the default capture size used by callers that enable
// body logging without an explicit limit.
const DefaultMaxBytes = 4 * 1024

// Sample is a size-bounded description of a body, safe to put into log
// fields or trace attributes.
type Sample struct {
	// Content is the (possibly truncated) body text. Empty when Binary is true.
	Content string `json:"content"`
	// Truncated reports whether the body was cut at the capture limit.
	Truncated bool `json:"truncated"`
	// Binary reports whether the body was skipped because the content is
	// binary or non-UTF8 (only metadata is kept).
	Binary bool `json:"binary"`
}

// SampleBytes builds a Sample from an in-memory body.
// maxBytes <= 0 returns an empty Sample, callers should check before calling.
func SampleBytes(b []byte, contentType string, maxBytes int) Sample {
	if maxBytes <= 0 {
		return Sample{}
	}

	truncated := len(b) > maxBytes
	if truncated {
		b = b[:maxBytes]
	}

	s := Sample{Truncated: truncated}
	if isBinary(contentType, b) {
		s.Binary = true
		return s
	}
	s.Content = string(b)
	return s
}

// ReadHead reads up to maxBytes+1 bytes from r to detect truncation. All
// read bytes are returned so the caller can write them back to the body
// (e.g. via io.MultiReader) before it is consumed again; only the first
// maxBytes are meaningful for logging, SampleBytes truncates them.
func ReadHead(r io.Reader, maxBytes int) (read []byte, truncated bool, err error) {
	if maxBytes <= 0 {
		return nil, false, nil
	}

	buf := make([]byte, maxBytes+1)
	n, err := io.ReadFull(r, buf)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		err = nil
	}
	if err != nil {
		return nil, false, err
	}

	return buf[:n], n > maxBytes, nil
}

// binaryPrefixes lists Content-Type prefixes that are never logged as text.
var binaryPrefixes = []string{
	"application/octet-stream",
	"application/pdf",
	"application/zip",
	"application/gzip",
	"application/x-gzip",
	"application/x-protobuf",
	"application/x-msgpack",
	"application/x-tar",
	"image/",
	"video/",
	"audio/",
	"font/",
	"multipart/",
}

// isBinary reports whether the body should not be logged as text, judged by
// Content-Type first and by content sniffing as a fallback (NUL byte or
// invalid UTF-8).
func isBinary(contentType string, head []byte) bool {
	ct := strings.ToLower(contentType)
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	for _, p := range binaryPrefixes {
		if strings.HasPrefix(ct, p) {
			return true
		}
	}

	if len(head) == 0 {
		return false
	}
	return bytes.IndexByte(head, 0) >= 0 || !utf8.Valid(head)
}
