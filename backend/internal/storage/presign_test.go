package storage

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestS3PresignerCreatesPathStylePutURL(t *testing.T) {
	now := time.Date(2026, time.June, 6, 9, 30, 0, 0, time.UTC)
	presigner, err := NewS3Presigner(S3Config{
		Endpoint:  "http://localhost:9000/base",
		Bucket:    "novotron-dev",
		AccessKey: "test-access",
		SecretKey: "test-secret",
		Region:    "ap-south-1",
		Now:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewS3Presigner: %v", err)
	}

	upload, err := presigner.PresignPutObject(context.Background(), "orgs/100/outlets/200/tasks/300/photo.jpg", "image/jpeg", 15*time.Minute)
	if err != nil {
		t.Fatalf("PresignPutObject: %v", err)
	}

	parsed, err := url.Parse(upload.URL)
	if err != nil {
		t.Fatalf("parse upload URL: %v", err)
	}
	if parsed.Scheme != "http" || parsed.Host != "localhost:9000" {
		t.Fatalf("upload URL host = %s://%s", parsed.Scheme, parsed.Host)
	}
	if parsed.EscapedPath() != "/base/novotron-dev/orgs/100/outlets/200/tasks/300/photo.jpg" {
		t.Fatalf("upload path = %q", parsed.EscapedPath())
	}
	query := parsed.Query()
	if query.Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" {
		t.Fatalf("algorithm = %q", query.Get("X-Amz-Algorithm"))
	}
	if query.Get("X-Amz-Date") != "20260606T093000Z" {
		t.Fatalf("date = %q", query.Get("X-Amz-Date"))
	}
	if query.Get("X-Amz-Expires") != "900" {
		t.Fatalf("expires = %q", query.Get("X-Amz-Expires"))
	}
	if query.Get("X-Amz-SignedHeaders") != "host" {
		t.Fatalf("signed headers = %q", query.Get("X-Amz-SignedHeaders"))
	}
	if !strings.Contains(query.Get("X-Amz-Credential"), "test-access/20260606/ap-south-1/s3/aws4_request") {
		t.Fatalf("credential = %q", query.Get("X-Amz-Credential"))
	}
	if query.Get("X-Amz-Signature") == "" {
		t.Fatal("signature is empty")
	}
	if upload.Headers["Content-Type"] != "image/jpeg" {
		t.Fatalf("Content-Type header = %q", upload.Headers["Content-Type"])
	}
	if !upload.ExpiresAt.Equal(now.Add(15 * time.Minute)) {
		t.Fatalf("expires_at = %s", upload.ExpiresAt)
	}
}

func TestS3PresignerRejectsUnsafeObjectKeys(t *testing.T) {
	presigner, err := NewS3Presigner(S3Config{
		Endpoint:  "http://localhost:9000",
		Bucket:    "novotron-dev",
		AccessKey: "test-access",
		SecretKey: "test-secret",
	})
	if err != nil {
		t.Fatalf("NewS3Presigner: %v", err)
	}

	for _, objectKey := range []string{"", "/x", "../x", "x//y", "x/./y"} {
		t.Run(objectKey, func(t *testing.T) {
			_, err := presigner.PresignPutObject(context.Background(), objectKey, "image/jpeg", time.Minute)
			if !errors.Is(err, ErrInvalidPresignRequest) {
				t.Fatalf("error = %v, want ErrInvalidPresignRequest", err)
			}
		})
	}
}
