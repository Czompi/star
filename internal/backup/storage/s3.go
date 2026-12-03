package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

type s3Storage struct {
	client   *s3.Client
	uploader *transfermanager.Client
	bucket   string
	prefix   string
}

func newS3(c Config) *s3Storage {
	region := c.S3Region
	if region == "" {
		region = "us-east-1"
	}

	options := s3.Options{
		Region:                     region,
		Credentials:                credentials.NewStaticCredentialsProvider(c.S3AccessKey, c.S3SecretKey, ""),
		UsePathStyle:               c.S3PathStyle,
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	}

	if c.S3Endpoint != "" {
		options.BaseEndpoint = aws.String(c.S3Endpoint)
	}

	client := s3.New(options)
	uploader := transfermanager.New(client, func(options *transfermanager.Options) {
		options.PartSizeBytes = 16 * 1024 * 1024
		options.Concurrency = 2
		options.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
	})

	return &s3Storage{
		client:   client,
		uploader: uploader,
		bucket:   c.S3Bucket,
		prefix:   c.Prefix(),
	}
}

func (s *s3Storage) Put(ctx context.Context, key string, body io.Reader) error {
	_, err := s.uploader.UploadObject(ctx, &transfermanager.UploadObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(s.prefix + key),
		Body:   body,
	})

	return simplify(err)
}

func (s *s3Storage) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	object, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(s.prefix + key),
	})

	if isMissing(err) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, simplify(err)
	}

	return object.Body, nil
}

func (s *s3Storage) Delete(ctx context.Context, keys ...string) error {
	for _, key := range keys {
		_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{
			Bucket: aws.String(s.bucket),
			Key:    aws.String(s.prefix + key),
		})

		if err != nil && !isMissing(err) {
			return simplify(err)
		}
	}

	return nil
}

func (s *s3Storage) List(ctx context.Context, prefix string) ([]Object, error) {
	paginator := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{
		Bucket: aws.String(s.bucket),
		Prefix: aws.String(s.prefix + prefix),
	})

	objects := []Object{}
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return nil, simplify(err)
		}

		for _, object := range page.Contents {
			objects = append(objects, Object{
				Key:          strings.TrimPrefix(aws.ToString(object.Key), s.prefix),
				Size:         aws.ToInt64(object.Size),
				LastModified: aws.ToTime(object.LastModified),
			})
		}
	}

	return objects, nil
}

func (s *s3Storage) DownloadURL(ctx context.Context, key string, filename string) (string, error) {
	request, err := s3.NewPresignClient(s.client).PresignGetObject(
		ctx,
		&s3.GetObjectInput{
			Bucket:                     aws.String(s.bucket),
			Key:                        aws.String(s.prefix + key),
			ResponseContentDisposition: aws.String(`attachment; filename="` + filename + `"`),
		},
		s3.WithPresignExpires(5*time.Minute),
	)

	if err != nil {
		return "", simplify(err)
	}

	return request.URL, nil
}

func isMissing(err error) bool {
	var missingKey *types.NoSuchKey
	var notFound *types.NotFound
	var status interface{ HTTPStatusCode() int }

	switch {
	case err == nil:
		return false
	case errors.As(err, &missingKey), errors.As(err, &notFound):
		return true
	case errors.As(err, &status):
		return status.HTTPStatusCode() == 404
	default:
		return false
	}
}

func simplify(err error) error {
	var apiError smithy.APIError
	var networkError *net.OpError

	switch {
	case err == nil:
		return nil
	case errors.As(err, &apiError):
		return fmt.Errorf("%s: %s", apiError.ErrorCode(), apiError.ErrorMessage())
	case errors.As(err, &networkError):
		return networkError
	default:
		return err
	}
}
