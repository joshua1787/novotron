// Package storage owns object-store URL signing helpers.
package storage

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultS3Region       = "us-east-1"
	maxPresignExpiry      = 7 * 24 * time.Hour
	unsignedPayloadMarker = "UNSIGNED-PAYLOAD"
)

// ErrInvalidPresignRequest means a caller supplied unsafe object-store input.
var ErrInvalidPresignRequest = errors.New("invalid presign request")

// PutObjectPresigner creates short-lived upload URLs.
type PutObjectPresigner interface {
	PresignPutObject(ctx context.Context, objectKey string, contentType string, expires time.Duration) (PresignedPutObject, error)
}

// PresignedPutObject contains a direct upload URL and required headers.
type PresignedPutObject struct {
	URL       string            `json:"url"`
	ExpiresAt time.Time         `json:"expires_at"`
	Headers   map[string]string `json:"headers,omitempty"`
}

// S3Config configures the MinIO/S3-compatible presigner.
type S3Config struct {
	Endpoint  string
	Bucket    string
	AccessKey string
	SecretKey string
	Region    string
	Now       func() time.Time
}

// S3Presigner signs path-style S3 PUT requests accepted by MinIO.
type S3Presigner struct {
	endpoint  *url.URL
	bucket    string
	accessKey string
	secretKey string
	region    string
	now       func() time.Time
}

// NewS3Presigner returns a MinIO-compatible presigner.
func NewS3Presigner(config S3Config) (*S3Presigner, error) {
	endpoint := strings.TrimRight(strings.TrimSpace(config.Endpoint), "/")
	bucket := strings.TrimSpace(config.Bucket)
	accessKey := strings.TrimSpace(config.AccessKey)
	secretKey := strings.TrimSpace(config.SecretKey)
	if endpoint == "" || bucket == "" || accessKey == "" || secretKey == "" {
		return nil, fmt.Errorf("%w: endpoint, bucket, access key, and secret key are required", ErrInvalidPresignRequest)
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("%w: endpoint", ErrInvalidPresignRequest)
	}
	if !validBucketName(bucket) {
		return nil, fmt.Errorf("%w: bucket", ErrInvalidPresignRequest)
	}

	region := strings.TrimSpace(config.Region)
	if region == "" {
		region = defaultS3Region
	}
	now := config.Now
	if now == nil {
		now = time.Now
	}

	return &S3Presigner{
		endpoint:  parsed,
		bucket:    bucket,
		accessKey: accessKey,
		secretKey: secretKey,
		region:    region,
		now:       now,
	}, nil
}

// PresignPutObject creates a pre-signed URL for a single object upload.
func (p *S3Presigner) PresignPutObject(ctx context.Context, objectKey string, contentType string, expires time.Duration) (PresignedPutObject, error) {
	if err := ctx.Err(); err != nil {
		return PresignedPutObject{}, err
	}
	if p == nil {
		return PresignedPutObject{}, fmt.Errorf("%w: presigner", ErrInvalidPresignRequest)
	}
	objectKey, err := normalizeObjectKey(objectKey)
	if err != nil {
		return PresignedPutObject{}, err
	}
	if expires <= 0 || expires > maxPresignExpiry {
		return PresignedPutObject{}, fmt.Errorf("%w: expires", ErrInvalidPresignRequest)
	}
	contentType = strings.TrimSpace(contentType)
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	now := p.now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	scope := strings.Join([]string{dateStamp, p.region, "s3", "aws4_request"}, "/")
	signedHeaders := "host"

	objectURL := *p.endpoint
	objectURL.Path = joinEscapedPath(objectURL.EscapedPath(), p.bucket, objectKey)
	objectURL.RawPath = objectURL.Path

	query := url.Values{}
	query.Set("X-Amz-Algorithm", "AWS4-HMAC-SHA256")
	query.Set("X-Amz-Credential", p.accessKey+"/"+scope)
	query.Set("X-Amz-Date", amzDate)
	query.Set("X-Amz-Expires", strconv.FormatInt(int64(expires.Seconds()), 10))
	query.Set("X-Amz-SignedHeaders", signedHeaders)

	canonicalQuery := canonicalQueryString(query)
	canonicalHeaders := "host:" + strings.ToLower(objectURL.Host) + "\n"
	canonicalRequest := strings.Join([]string{
		"PUT",
		objectURL.EscapedPath(),
		canonicalQuery,
		canonicalHeaders,
		signedHeaders,
		unsignedPayloadMarker,
	}, "\n")

	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		hexSHA256(canonicalRequest),
	}, "\n")
	signature := signAWSV4(p.secretKey, dateStamp, p.region, stringToSign)
	query.Set("X-Amz-Signature", signature)
	objectURL.RawQuery = canonicalQueryString(query)

	return PresignedPutObject{
		URL:       objectURL.String(),
		ExpiresAt: now.Add(expires),
		Headers: map[string]string{
			"Content-Type": contentType,
		},
	}, nil
}

func normalizeObjectKey(objectKey string) (string, error) {
	objectKey = strings.TrimSpace(objectKey)
	if objectKey == "" || strings.HasPrefix(objectKey, "/") || len(objectKey) > 1024 {
		return "", fmt.Errorf("%w: object key", ErrInvalidPresignRequest)
	}
	clean := path.Clean(objectKey)
	if clean == "." || clean != objectKey {
		return "", fmt.Errorf("%w: object key", ErrInvalidPresignRequest)
	}
	for _, part := range strings.Split(objectKey, "/") {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("%w: object key", ErrInvalidPresignRequest)
		}
	}

	return objectKey, nil
}

func validBucketName(bucket string) bool {
	if len(bucket) < 3 || len(bucket) > 63 {
		return false
	}
	for _, char := range bucket {
		if char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '-' || char == '.' {
			continue
		}
		return false
	}

	return true
}

func joinEscapedPath(basePath string, bucket string, objectKey string) string {
	segments := []string{}
	for _, segment := range strings.Split(strings.Trim(basePath, "/"), "/") {
		if segment != "" {
			segments = append(segments, segment)
		}
	}
	segments = append(segments, bucket)
	segments = append(segments, strings.Split(objectKey, "/")...)
	for index, segment := range segments {
		segments[index] = url.PathEscape(segment)
	}

	return "/" + strings.Join(segments, "/")
}

func canonicalQueryString(values url.Values) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	pairs := make([]string, 0, len(keys))
	for _, key := range keys {
		encodedKey := awsQueryEscape(key)
		sortedValues := append([]string(nil), values[key]...)
		sort.Strings(sortedValues)
		for _, value := range sortedValues {
			pairs = append(pairs, encodedKey+"="+awsQueryEscape(value))
		}
	}

	return strings.Join(pairs, "&")
}

func awsQueryEscape(value string) string {
	return strings.ReplaceAll(url.QueryEscape(value), "+", "%20")
}

func hexSHA256(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func signAWSV4(secretKey string, dateStamp string, region string, stringToSign string) string {
	dateKey := hmacSHA256([]byte("AWS4"+secretKey), dateStamp)
	regionKey := hmacSHA256(dateKey, region)
	serviceKey := hmacSHA256(regionKey, "s3")
	signingKey := hmacSHA256(serviceKey, "aws4_request")
	signature := hmacSHA256(signingKey, stringToSign)

	return hex.EncodeToString(signature)
}

func hmacSHA256(key []byte, value string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(value))
	return mac.Sum(nil)
}
