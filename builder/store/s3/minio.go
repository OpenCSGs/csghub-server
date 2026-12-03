package s3

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/minio/sha256-simd"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"opencsg.com/csghub-server/common/config"
)

const (
	S3_TMP_DIR         = "lfs/tmp/"
	MINIO_PUT_PARALLEL = 5
	MINIO_PART_SIZE    = 5 << 20
)

var tracer trace.Tracer

func init() {
	tracer = otel.Tracer("builder.store.s3")
}

var bucketLookupMapping = map[string]minio.BucketLookupType{
	"auto": minio.BucketLookupAuto,
	"dns":  minio.BucketLookupDNS,
	"path": minio.BucketLookupPath,
}

// ClientOption customizes an S3 client's transport without changing shared defaults.
type ClientOption func(*minio.Options)

// WithTransport installs a caller-owned transport, for example LFS byte observation.
func WithTransport(transport http.RoundTripper) ClientOption {
	return func(options *minio.Options) { options.Transport = transport }
}

// clientOptions preserves common S3 signing and endpoint behavior before customization.
func clientOptions(cfg *config.Config, lookup minio.BucketLookupType, options []ClientOption) *minio.Options {
	result := &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.S3.AccessKeyID, cfg.S3.AccessKeySecret, ""),
		Secure: cfg.S3.EnableSSL, BucketLookup: lookup, Region: cfg.S3.Region,
	}
	for _, option := range options {
		option(result)
	}
	return result
}

// NewMinioCore creates the multipart client with optional transport instrumentation.
func NewMinioCore(cfg *config.Config, options ...ClientOption) (Core, error) {
	var bucketLookupType minio.BucketLookupType
	if val, ok := bucketLookupMapping[cfg.S3.BucketLookup]; ok {
		bucketLookupType = val
	} else {
		bucketLookupType = minio.BucketLookupAuto
	}
	core, err := minio.NewCore(cfg.S3.Endpoint, clientOptions(cfg, bucketLookupType, options))
	if err != nil {
		return nil, fmt.Errorf("failed to init s3 core, error:%w", err)
	}
	core.SetS3EnableDualstack(cfg.S3.EnableDualstack)

	return core, nil
}

type MinioClient interface {
	ComposeObject(context.Context, minio.CopyDestOptions, ...minio.CopySrcOptions) (minio.UploadInfo, error)
	PresignedGetObject(ctx context.Context, bucketName, objectName string, expires time.Duration, reqParams url.Values) (*url.URL, error)
	PutObject(ctx context.Context, bucketName, objectName string, reader io.Reader, objectSize int64,
		opts minio.PutObjectOptions,
	) (info minio.UploadInfo, err error)
	StatObject(ctx context.Context, bucketName, objectName string, opts minio.StatObjectOptions) (minio.ObjectInfo, error)
	RemoveObject(ctx context.Context, bucketName, objectName string, opts minio.RemoveObjectOptions) error
	RemoveObjects(ctx context.Context, bucketName string, objectsCh <-chan minio.ObjectInfo, opts minio.RemoveObjectsOptions) <-chan minio.RemoveObjectError
	PresignedPutObject(ctx context.Context, bucketName, objectName string, expires time.Duration) (u *url.URL, err error)
	PresignHeader(ctx context.Context, method, bucketName, objectName string, expires time.Duration, reqParams url.Values, extraHeaders http.Header) (u *url.URL, err error)
	CopyObject(ctx context.Context, dst minio.CopyDestOptions, src minio.CopySrcOptions) (minio.UploadInfo, error)
	GetObject(ctx context.Context, bucketName, objectName string, opts minio.GetObjectOptions) (*minio.Object, error)
	ListObjects(ctx context.Context, bucketName string, opts minio.ListObjectsOptions) <-chan minio.ObjectInfo
	PresignedPostPolicy(ctx context.Context, policy *minio.PostPolicy) (u *url.URL, formData map[string]string, err error)
}

type Client interface {
	MinioClient
	UploadAndValidate(ctx context.Context, bucketName, objectName string, reader io.Reader, objectSize int64) (minio.UploadInfo, error)
}

type Core interface {
	PresignHeader(ctx context.Context, method, bucketName, objectName string, expires time.Duration, reqParams url.Values, extraHeaders http.Header) (u *url.URL, err error)
	NewMultipartUpload(ctx context.Context, bucket, object string, opts minio.PutObjectOptions) (uploadID string, err error)
	CompleteMultipartUpload(ctx context.Context, bucket, object, uploadID string, parts []minio.CompletePart, opts minio.PutObjectOptions) (minio.UploadInfo, error)
	PutObjectPart(ctx context.Context, bucket, object, uploadID string, partID int, data io.Reader, size int64, opts minio.PutObjectPartOptions) (minio.ObjectPart, error)
	ListObjectParts(ctx context.Context, bucket, object, uploadID string, partNumberMarker, maxParts int) (result minio.ListObjectPartsResult, err error)
	AbortMultipartUpload(ctx context.Context, bucket, object, uploadID string) error
}

func uploadAndValidate(ctx context.Context, client MinioClient, bucketName, objectName string, reader io.Reader, objectSize int64) (minio.UploadInfo, error) {
	var rawName, tmpName, oid string
	ctx, span := tracer.Start(ctx, "s3.UploadAndValidate")
	defer span.End()
	span.SetAttributes(attribute.Int64("size", objectSize))

	h := sha256.New()
	reader = io.TeeReader(reader, h)
	if strings.HasPrefix(objectName, "lfs/") {
		rawName = strings.TrimPrefix(objectName, "lfs/")
		tmpName = S3_TMP_DIR + uuid.NewString()
		oid = strings.Join(strings.Split(rawName, "/"), "")
	} else {
		tmpName = objectName
		oid = strings.Join(strings.Split(objectName, "/")[4:], "")
	}

	// Let the S3 client choose a larger part size when 5 MiB would exceed
	// the 10,000-part limit for a validated multipart upload.
	partSize := uint64(MINIO_PART_SIZE)
	if objectSize > 10_000*int64(partSize) {
		partSize = 0
	}
	// upload to tmp dir
	info, err := client.PutObject(ctx, bucketName, tmpName, reader, objectSize, minio.PutObjectOptions{
		ContentType:           "application/octet-stream",
		SendContentMd5:        true,
		ConcurrentStreamParts: true,
		NumThreads:            MINIO_PUT_PARALLEL,
		PartSize:              partSize,
	})
	span.AddEvent("put object to tmp bucket done")
	if err != nil {
		return info, err
	}
	if strings.HasPrefix(objectName, "repos/") {
		return info, nil
	}

	defer func() {
		func() {
			err := client.RemoveObject(ctx, bucketName, tmpName, minio.RemoveObjectOptions{})
			if err != nil {
				slog.Error("minio remove file failed", slog.Any("error", err))
			}
		}()
	}()

	if info.Size != objectSize {
		err := fmt.Errorf("LFSObject: expected size %d, got %d", objectSize, info.Size)
		return minio.UploadInfo{}, err
	}
	checksum := hex.EncodeToString(h.Sum(nil))
	if !bytes.Equal([]byte(checksum), []byte(oid)) {
		err := fmt.Errorf("LFSObject: expected sha256 %s, got %s", oid, checksum)
		return minio.UploadInfo{}, err
	}
	span.AddEvent("validate checksum done")

	dst := minio.CopyDestOptions{Bucket: bucketName, Object: objectName}
	src := minio.CopySrcOptions{Bucket: bucketName, Object: tmpName}
	if objectSize > 5<<30 {
		return client.ComposeObject(ctx, dst, src)
	}
	return client.CopyObject(ctx, dst, src)
}
