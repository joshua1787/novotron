package storage

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const defaultObjectPutExpiry = 15 * time.Minute

// ObjectWriter writes completed artifacts into object storage.
type ObjectWriter interface {
	PutObject(ctx context.Context, objectKey string, contentType string, body []byte) (StoredObject, error)
}

// StoredObject describes an artifact after it has been written.
type StoredObject struct {
	ObjectKey   string `json:"object_key"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
	ETag        string `json:"etag,omitempty"`
}

// S3ObjectWriter uploads objects to MinIO/S3-compatible storage.
type S3ObjectWriter struct {
	presigner *S3Presigner
	client    *http.Client
}

// NewS3ObjectWriter returns a MinIO-compatible object writer.
func NewS3ObjectWriter(config S3Config) (*S3ObjectWriter, error) {
	presigner, err := NewS3Presigner(config)
	if err != nil {
		return nil, err
	}

	return &S3ObjectWriter{
		presigner: presigner,
		client:    http.DefaultClient,
	}, nil
}

// PutObject uploads body to the configured bucket using a short-lived signed URL.
func (w *S3ObjectWriter) PutObject(ctx context.Context, objectKey string, contentType string, body []byte) (StoredObject, error) {
	if err := ctx.Err(); err != nil {
		return StoredObject{}, err
	}
	if w == nil || w.presigner == nil {
		return StoredObject{}, fmt.Errorf("%w: object writer", ErrInvalidPresignRequest)
	}
	contentType = strings.TrimSpace(contentType)
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	upload, err := w.presigner.PresignPutObject(ctx, objectKey, contentType, defaultObjectPutExpiry)
	if err != nil {
		return StoredObject{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, upload.URL, bytes.NewReader(body))
	if err != nil {
		return StoredObject{}, fmt.Errorf("create object PUT request: %w", err)
	}
	for key, value := range upload.Headers {
		request.Header.Set(key, value)
	}
	request.ContentLength = int64(len(body))

	client := w.client
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(request)
	if err != nil {
		return StoredObject{}, fmt.Errorf("put object: %w", err)
	}
	defer func() {
		_ = response.Body.Close()
	}()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		message, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return StoredObject{}, fmt.Errorf("put object %q failed with status %d: %s", objectKey, response.StatusCode, strings.TrimSpace(string(message)))
	}

	return StoredObject{
		ObjectKey:   objectKey,
		ContentType: contentType,
		SizeBytes:   int64(len(body)),
		ETag:        strings.Trim(response.Header.Get("ETag"), `"`),
	}, nil
}
