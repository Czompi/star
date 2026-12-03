package storage

import (
	"context"
	"errors"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

type Provider string

const (
	ProviderDisabled Provider = "disabled"
	ProviderS3       Provider = "s3"
)

var ErrNotFound = errors.New("the object does not exist in backup storage")

type Object struct {
	Key          string
	Size         int64
	LastModified time.Time
}

type Storage interface {
	Put(ctx context.Context, key string, body io.Reader) error
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, keys ...string) error
	List(ctx context.Context, prefix string) ([]Object, error)
	DownloadURL(ctx context.Context, key string, filename string) (string, error)
}

type Config struct {
	Provider    Provider
	S3Endpoint  string
	S3Region    string
	S3Bucket    string
	S3Prefix    string
	S3AccessKey string
	S3SecretKey string
	S3PathStyle bool
}

func (c Config) IsEnabled() bool {
	return c.Provider != ProviderDisabled
}

func (c Config) Prefix() string {
	prefix := strings.Trim(c.S3Prefix, "/")
	if prefix == "" {
		return ""
	}

	return prefix + "/"
}

func (c Config) Validate() error {
	switch c.Provider {
	case ProviderDisabled:
		return nil
	case ProviderS3:
		return c.validateS3()
	default:
		return fiber.NewError(400, "Unknown backup storage provider")
	}
}

func (c Config) validateS3() error {
	if c.S3Bucket == "" {
		return fiber.NewError(400, "S3 requires a bucket")
	}

	if c.S3AccessKey == "" || c.S3SecretKey == "" {
		return fiber.NewError(400, "S3 requires an access key and a secret key")
	}

	if strings.Contains(c.S3Prefix, "..") {
		return fiber.NewError(400, "The S3 prefix may not contain \"..\"")
	}

	if c.S3Endpoint == "" {
		return nil
	}

	endpoint, err := url.Parse(c.S3Endpoint)
	if err != nil || (endpoint.Scheme != "https" && endpoint.Scheme != "http") || endpoint.Host == "" {
		return fiber.NewError(400, "The S3 endpoint must be a full URL, such as https://s3.example.com")
	}

	return nil
}

func (c Config) Describe() string {
	switch c.Provider {
	case ProviderS3:
		return "S3 (" + c.S3Bucket + ")"
	default:
		return "nothing"
	}
}

func New(c Config) (Storage, error) {
	switch c.Provider {
	case ProviderS3:
		return newS3(c), nil
	default:
		return nil, fiber.NewError(400, "Backup storage is not configured")
	}
}
