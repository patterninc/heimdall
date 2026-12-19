package aws

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"regexp"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

var (
	rxS3Path = regexp.MustCompile(`^s3://([^/]+)/(.*)$`)
)

// WriteToS3 writes a file to S3, providing the same interface as os.WriteFile function
func WriteToS3(ctx context.Context, name string, data []byte, _ os.FileMode) error {

	bucket, key, err := parseS3Path(name)
	if err != nil {
		return err
	}

	// upload file
	awsConfig, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return err
	}

	// Create an S3 client
	svc := s3.NewFromConfig(awsConfig, func(o *s3.Options) {
		o.UsePathStyle = true
	})

	// Create a PutObject request to upload the file
	if _, err := svc.PutObject(ctx, &s3.PutObjectInput{
		Bucket: &bucket,
		Key:    &key,
		Body:   bytes.NewReader(data),
	}); err != nil {
		return err
	}

	return nil

}

// ReadFromS3 returns the object body as a streaming reader plus its content length.
// The caller is responsible for closing the reader.
func ReadFromS3(ctx context.Context, name string) (io.ReadCloser, int64, error) {

	bucket, key, err := parseS3Path(name)
	if err != nil {
		return nil, 0, err
	}

	awsConfig, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, 0, err
	}

	svc := s3.NewFromConfig(awsConfig, func(o *s3.Options) {
		o.UsePathStyle = true
	})

	getObjectOutput, err := svc.GetObject(ctx, &s3.GetObjectInput{
		Bucket: &bucket,
		Key:    &key,
	})
	if err != nil {
		return nil, 0, err
	}

	if getObjectOutput == nil || getObjectOutput.Body == nil {
		return nil, 0, nil
	}

	contentLength := int64(0)
	if getObjectOutput.ContentLength != nil {
		contentLength = *getObjectOutput.ContentLength
	}

	return getObjectOutput.Body, contentLength, nil

}

func StreamToS3(ctx context.Context, name string, write func(io.Writer) error) error {

	bucket, key, err := parseS3Path(name)
	if err != nil {
		return err
	}

	awsConfig, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return err
	}

	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(write(pw)) }()
	defer pr.Close()

	svc := s3.NewFromConfig(awsConfig, func(o *s3.Options) {
		o.UsePathStyle = true
	})

	_, err = transfermanager.New(svc).UploadObject(ctx, &transfermanager.UploadObjectInput{
		Bucket: &bucket,
		Key:    &key,
		Body:   pr,
	})

	return err

}

func parseS3Path(name string) (string, string, error) {

	// let's parse name
	matches := rxS3Path.FindStringSubmatch(name)

	if len(matches) != 3 {
		return ``, ``, fmt.Errorf("unexpected s3 path: %s", name)
	}

	return matches[1], matches[2], nil

}
