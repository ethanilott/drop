// Package store moves files and clipboard text through an S3 bucket.
package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

// The CLI uses the same keys, so both see the same files and clipboard.
const (
	filePrefix = "files/"
	clipKey    = "clip.txt"
)

// Larger files are sent in parts, so a dropped connection only repeats one part.
// Smaller ones go in one request, which reports progress more smoothly.
const partsOver = 100 << 20

type Store struct {
	client *s3.Client
	bucket string
}

type File struct {
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}

// Files lists the bucket's files, newest first.
func (s *Store) Files(ctx context.Context) ([]File, error) {
	files := []File{}
	pages := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{
		Bucket: &s.bucket,
		Prefix: aws.String(filePrefix),
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, o := range page.Contents {
			files = append(files, File{
				Name:     strings.TrimPrefix(*o.Key, filePrefix),
				Size:     aws.ToInt64(o.Size),
				Modified: aws.ToTime(o.LastModified),
			})
		}
	}
	slices.SortStableFunc(files, func(a, b File) int { return b.Modified.Compare(a.Modified) })
	return files, nil
}

// Upload sends a local file, replacing any file with the same name.
func (s *Store) Upload(ctx context.Context, path string, progress func(sent int64)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.IsDir() {
		return errors.New("folders can't be sent, zip it first")
	}
	if info.Size() > partsOver {
		return s.uploadParts(ctx, f, progress)
	}

	_, err = s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        &s.bucket,
		Key:           aws.String(filePrefix + info.Name()),
		Body:          &progressReader{Reader: f, report: progress},
		ContentLength: aws.Int64(info.Size()),
	})
	return err
}

func (s *Store) uploadParts(ctx context.Context, f *os.File, progress func(sent int64)) error {
	client := transfermanager.New(s.client, func(o *transfermanager.Options) {
		// Progress only moves when a part is done, so send few and small ones.
		o.PartSizeBytes = 5 << 20
		o.Concurrency = 3
		// Without this, the parts of a cancelled upload are left in the bucket.
		o.FailTimeout = 10 * time.Second
		o.ObjectProgressListeners.Register(partProgress(progress))
	})
	_, err := client.UploadObject(ctx, &transfermanager.UploadObjectInput{
		Bucket: &s.bucket,
		Key:    aws.String(filePrefix + filepath.Base(f.Name())),
		Body:   f,
	})
	return err
}

type partProgress func(sent int64)

func (p partProgress) OnObjectBytesTransferred(_ context.Context, e *transfermanager.ObjectBytesTransferredEvent) {
	p(e.BytesTransferred)
}

// Download saves a file into dir and returns the path it was saved to.
func (s *Store) Download(ctx context.Context, name, dir string, progress func(received int64)) (string, error) {
	// Names come from the bucket, so make sure they can't point outside dir.
	if !filepath.IsLocal(name) || filepath.Base(name) != name {
		return "", errors.New("this file name can't be saved on this computer")
	}

	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: &s.bucket,
		Key:    aws.String(filePrefix + name),
	})
	if err != nil {
		return "", err
	}
	defer out.Body.Close()

	f, err := createUnique(dir, name)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(f, &progressReader{Reader: out.Body, report: progress})
	if err = errors.Join(err, f.Close()); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

func (s *Store) Delete(ctx context.Context, name string) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: &s.bucket,
		Key:    aws.String(filePrefix + name),
	})
	return err
}

// createUnique creates name in dir, adding a number if it is already taken.
func createUnique(dir, name string) (*os.File, error) {
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 1; ; i++ {
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if !errors.Is(err, os.ErrExist) {
			return f, err
		}
		name = fmt.Sprintf("%s (%d)%s", base, i, ext)
	}
}

func (s *Store) SetClip(ctx context.Context, text string) error {
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      &s.bucket,
		Key:         aws.String(clipKey),
		Body:        strings.NewReader(text),
		ContentType: aws.String("text/plain; charset=utf-8"),
	})
	return err
}

func (s *Store) Clip(ctx context.Context) (string, error) {
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: aws.String(clipKey)})
	if _, ok := errors.AsType[*types.NoSuchKey](err); ok {
		return "", errors.New("no clipboard text has been sent yet")
	}
	if err != nil {
		return "", err
	}
	defer out.Body.Close()
	text, err := io.ReadAll(out.Body)
	return string(text), err
}

// Message turns an error into something short enough to show in the app.
func Message(err error) string {
	if login, ok := errors.AsType[loginError](err); ok {
		return login.Error()
	}
	if api, ok := errors.AsType[smithy.APIError](err); ok {
		if api.ErrorMessage() != "" {
			return api.ErrorMessage()
		}
		return api.ErrorCode()
	}
	if file, ok := errors.AsType[*fs.PathError](err); ok {
		return file.Err.Error()
	}
	if offline(err) {
		return "can't reach AWS, check your connection"
	}
	return err.Error()
}

func offline(err error) bool {
	// Errors from files also match net.Error, through the system error inside them.
	if _, ok := errors.AsType[*fs.PathError](err); ok {
		return false
	}
	_, ok := errors.AsType[net.Error](err)
	return ok
}

type progressReader struct {
	io.Reader
	pos    int64
	report func(int64)
}

func (r *progressReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.pos += int64(n)
	r.report(r.pos)
	return n, err
}

// Seek lets the SDK measure an upload and rewind it for a retry.
func (r *progressReader) Seek(offset int64, whence int) (int64, error) {
	pos, err := r.Reader.(io.Seeker).Seek(offset, whence)
	r.pos = pos
	return pos, err
}
