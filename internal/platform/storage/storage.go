package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"io"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

type Config struct {
	Endpoint  string // R2: https://<account>.r2.cloudflarestorage.com | MinIO: http://localhost:9000
	AccessKey string
	SecretKey string
	Region    string // "auto" for R2
}

type Client struct {
	s3      *s3.Client
	presign *s3.PresignClient
}

func New(ctx context.Context, c Config) (*Client, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion(c.Region),
		awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(c.AccessKey, c.SecretKey, "")),
	)
	if err != nil {
		return nil, err
	}

	cl := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(c.Endpoint)
		o.UsePathStyle = true
		// Newer SDK versions add CRC32 checksums by default, which breaks
		// presigned PUTs on R2/MinIO. Only compute them when required.
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})

	return &Client{s3: cl, presign: s3.NewPresignClient(cl)}, nil
}

type PresignedPut struct {
	URL     string
	Headers map[string]string // headers the client MUST send
}

func (c *Client) PresignPut(ctx context.Context, bucket, key, contentType string,
	size int64, ttl time.Duration) (PresignedPut, error) {

	req, err := c.presign.PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(bucket),
		Key:           aws.String(key),
		ContentType:   aws.String(contentType),
		IfNoneMatch:   aws.String("*"),
		ContentLength: aws.Int64(size), // signed: R2 rejects any other size
	}, s3.WithPresignExpires(ttl))
	if err != nil {
		return PresignedPut{}, err
	}

	return PresignedPut{
		URL:     req.URL,
		Headers: map[string]string{"Content-Type": contentType, "If-None-Match": "*"},
	}, nil
}

// Head is used by POST /tracks to confirm the upload really exists.
func (c *Client) Head(ctx context.Context, bucket, key string) (size int64, err error) {
	out, err := c.s3.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return 0, err
	}
	return aws.ToInt64(out.ContentLength), nil
}

func (c *Client) Download(ctx context.Context, bucket, key string) ([]byte, error) {
	out, err := c.s3.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, err
	}
	defer out.Body.Close()
	return io.ReadAll(out.Body)
}

func (c *Client) Upload(ctx context.Context, bucket, key, contentType string, data []byte) error {
	_, err := c.s3.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(bucket),
		Key:           aws.String(key),
		Body:          bytes.NewReader(data),
		ContentType:   aws.String(contentType),
		ContentLength: aws.Int64(int64(len(data))),
	})
	return err
}

func (c *Client) EnsureBucket(ctx context.Context, bucket string) error {
	_, err := c.s3.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(bucket)})
	if err == nil {
		return nil
	}
	_, err = c.s3.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	return err
}

func IsNotFound(err error) bool {
	var nf *types.NotFound
	return errors.As(err, &nf)
}

func (c *Client) Delete(ctx context.Context, bucket, key string) error {
	_, err := c.s3.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	return err
}

// DeleteTrackMedia only removes the generated HLS directory for a single track.
func (c *Client) DeleteTrackMedia(ctx context.Context, bucket string, id int64) error {
	if id <= 0 {
		return errors.New("invalid track id")
	}
	prefix := fmt.Sprintf("hls/%d/", id)
	pages := s3.NewListObjectsV2Paginator(c.s3, &s3.ListObjectsV2Input{Bucket: aws.String(bucket), Prefix: aws.String(prefix)})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return err
		}
		var keys []types.ObjectIdentifier
		for _, obj := range page.Contents {
			if obj.Key != nil && strings.HasPrefix(*obj.Key, prefix) {
				keys = append(keys, types.ObjectIdentifier{Key: obj.Key})
			}
		}
		if len(keys) == 0 {
			continue
		}
		out, err := c.s3.DeleteObjects(ctx, &s3.DeleteObjectsInput{Bucket: aws.String(bucket), Delete: &types.Delete{Objects: keys}})
		if err != nil {
			return err
		}
		if len(out.Errors) > 0 {
			return fmt.Errorf("deleting track %d: %s", id, aws.ToString(out.Errors[0].Code))
		}
	}
	return nil
}
