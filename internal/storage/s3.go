// Package storage keeps compressed private state and a separate public projection.
package storage

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/designa-team/designa-uptime/internal/monitor"
)

type S3 struct {
	Client                  *s3.Client
	StateBucket, SiteBucket string
}

func (s S3) Load(ctx context.Context) (monitor.State, string, error) {
	var state monitor.State
	obj, err := s.Client.GetObject(ctx, &s3.GetObjectInput{Bucket: &s.StateBucket, Key: aws.String("state.json")})
	var missing *types.NoSuchKey
	if errors.As(err, &missing) {
		return state, "", nil
	}
	if err != nil {
		return state, "", err
	}
	defer obj.Body.Close()
	var r io.Reader = obj.Body
	if aws.ToString(obj.ContentEncoding) == "gzip" {
		gz, err := gzip.NewReader(r)
		if err != nil {
			return state, "", err
		}
		defer gz.Close()
		r = gz
	}
	decoder := json.NewDecoder(r)
	if err = decoder.Decode(&state); err != nil {
		return state, "", err
	}
	// Read through the gzip trailer so a bad checksum cannot pass as valid state.
	if decoder.Decode(&struct{}{}) != io.EOF {
		return state, "", errors.New("invalid checkpoint trailer")
	}
	if obj.ETag == nil || state.Round.IsZero() {
		return state, "", errors.New("invalid checkpoint")
	}
	return state, *obj.ETag, nil
}

func (s S3) Save(ctx context.Context, state *monitor.State, etag string) (string, error) {
	var buf bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err := json.NewEncoder(gz).Encode(state); err != nil {
		return "", err
	}
	if err := gz.Close(); err != nil {
		return "", err
	}
	in := &s3.PutObjectInput{Bucket: &s.StateBucket, Key: aws.String("state.json"), Body: bytes.NewReader(buf.Bytes()), ContentType: aws.String("application/json"), ContentEncoding: aws.String("gzip")}
	if etag == "" {
		in.IfNoneMatch = aws.String("*")
	} else {
		in.IfMatch = &etag
	}
	obj, err := s.Client.PutObject(ctx, in)
	if err != nil {
		return "", err
	}
	if obj.ETag == nil {
		return "", errors.New("missing state ETag")
	}
	return *obj.ETag, nil
}

func (s S3) Archive(ctx context.Context, key string, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = s.Client.PutObject(ctx, &s3.PutObjectInput{Bucket: &s.StateBucket, Key: &key, Body: bytes.NewReader(b), ContentType: aws.String("application/json"), IfNoneMatch: aws.String("*")})
	var api smithy.APIError
	if errors.As(err, &api) && api.ErrorCode() == "PreconditionFailed" {
		return nil
	}
	return err
}

func (s S3) Publish(ctx context.Context, status monitor.Status) error {
	b, err := json.Marshal(status)
	if err != nil {
		return err
	}
	_, err = s.Client.PutObject(ctx, &s3.PutObjectInput{Bucket: &s.SiteBucket, Key: aws.String("status.json"), Body: bytes.NewReader(b), ContentType: aws.String("application/json"), CacheControl: aws.String("public, max-age=60")})
	return err
}
