package store

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type object struct {
	body     string
	modified time.Time
}

// fakeS3 implements the few S3 and STS calls the package makes.
type fakeS3 struct {
	mu       sync.Mutex
	objects  map[string]object // "bucket/key"
	buckets  map[string]bool
	settings map[string]string // "publicAccessBlock", "policy", ...
	uploads  map[string]int    // size of each unfinished upload in parts
	fail     string            // setting to reject
	badLogin bool
}

func startS3(t *testing.T) *fakeS3 {
	f := &fakeS3{objects: map[string]object{}, buckets: map[string]bool{"drop-test": true}, settings: map[string]string{}, uploads: map[string]int{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("AppData", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("DROP_BUCKET", "")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_REGION", "")
	t.Setenv("AWS_DEFAULT_REGION", "")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(home, "aws", "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(home, "aws", "credentials"))
	t.Setenv("AWS_ENDPOINT_URL", srv.URL)
	t.Setenv("AWS_ENDPOINT_URL_SSO", srv.URL) // the SDK ignores the one above for sign-in
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	return f
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")

	switch {
	case r.URL.Path == "/federation/credentials": // browser sign-in
		fmt.Fprintf(w, `{"roleCredentials":{"accessKeyId":"SSO","secretAccessKey":"S","sessionToken":"T","expiration":%d}}`, time.Now().Add(time.Hour).UnixMilli())
	case bucket == "" && r.Method == "POST":
		if f.badLogin {
			w.WriteHeader(403)
			io.WriteString(w, `<ErrorResponse><Error><Code>InvalidClientTokenId</Code><Message>The key is invalid.</Message></Error></ErrorResponse>`)
			return
		}
		io.WriteString(w, `<GetCallerIdentityResponse><GetCallerIdentityResult/></GetCallerIdentityResponse>`)
	case bucket == "":
		io.WriteString(w, `<ListAllMyBucketsResult><Buckets>`)
		for name := range f.buckets {
			if strings.HasPrefix(name, r.URL.Query().Get("prefix")) {
				io.WriteString(w, `<Bucket><Name>`+name+`</Name></Bucket>`)
			}
		}
		io.WriteString(w, `</Buckets></ListAllMyBucketsResult>`)
	case key == "" && r.Method == "PUT":
		for _, name := range []string{"publicAccessBlock", "encryption", "lifecycle", "policy"} {
			if !r.URL.Query().Has(name) {
				continue
			}
			if f.fail == name {
				w.WriteHeader(403)
				io.WriteString(w, `<Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`)
				return
			}
			f.settings[name] = string(body)
			return
		}
		f.buckets[bucket] = true
		f.settings["create"] = string(body)
	case key == "" && r.Method == "DELETE":
		delete(f.buckets, bucket)
		w.WriteHeader(204)
	case key == "" && r.Method == "GET" && r.URL.Query().Has("lifecycle"):
		if f.fail == "lifecycle" {
			w.WriteHeader(403)
			io.WriteString(w, `<Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`)
			return
		}
		if f.settings["lifecycle"] == "" {
			w.WriteHeader(404)
			io.WriteString(w, `<Error><Code>NoSuchLifecycleConfiguration</Code><Message>None</Message></Error>`)
			return
		}
		io.WriteString(w, f.settings["lifecycle"])
	case key == "" && r.Method == "HEAD":
		if !f.buckets[bucket] {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("x-amz-bucket-region", "eu-west-1")
		w.WriteHeader(301)
	case key == "":
		type content struct {
			Key          string
			Size         int
			LastModified string
		}
		var list struct {
			XMLName  xml.Name `xml:"ListBucketResult"`
			Contents []content
		}
		for k, o := range f.objects {
			if k, ok := strings.CutPrefix(k, bucket+"/"); ok && strings.HasPrefix(k, r.URL.Query().Get("prefix")) {
				list.Contents = append(list.Contents, content{k, len(o.body), o.modified.Format(time.RFC3339)})
			}
		}
		xml.NewEncoder(w).Encode(list)
	case r.Method == "POST" && r.URL.Query().Has("uploads"):
		f.uploads[key] = 0
		io.WriteString(w, `<InitiateMultipartUploadResult><UploadId>`+url.QueryEscape(key)+`</UploadId></InitiateMultipartUploadResult>`)
	case r.Method == "PUT" && r.URL.Query().Has("uploadId"):
		f.uploads[key] += len(body)
		w.Header().Set("ETag", `"x"`)
	case r.Method == "POST":
		f.objects[bucket+"/"+key] = object{fmt.Sprintf("%d bytes in parts", f.uploads[key]), time.Now()}
		delete(f.uploads, key)
		io.WriteString(w, `<CompleteMultipartUploadResult><ETag>"x"</ETag></CompleteMultipartUploadResult>`)
	case r.Method == "DELETE" && r.URL.Query().Has("uploadId"):
		delete(f.uploads, key)
		w.WriteHeader(204)
	case r.Method == "PUT":
		f.objects[bucket+"/"+key] = object{string(body), time.Now()}
	case r.Method == "DELETE":
		delete(f.objects, bucket+"/"+key)
		w.WriteHeader(204)
	default:
		o, ok := f.objects[bucket+"/"+key]
		if !ok {
			w.WriteHeader(404)
			io.WriteString(w, `<Error><Code>NoSuchKey</Code><Message>The specified key does not exist.</Message></Error>`)
			return
		}
		io.WriteString(w, o.body)
	}
}

func open(t *testing.T) *Store {
	t.Helper()
	s, _, err := Open(t.Context(), Config{Bucket: "drop-test", Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func ignore(int64) {}

func TestFilesNewestFirst(t *testing.T) {
	f := startS3(t)
	now := time.Now()
	f.objects["drop-test/files/old.txt"] = object{"a", now.Add(-time.Hour)}
	f.objects["drop-test/files/new.txt"] = object{"abc", now}
	f.objects["drop-test/clip.txt"] = object{"clip", now}

	files, err := open(t).Files(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0].Name != "new.txt" || files[1].Name != "old.txt" {
		t.Fatalf("got %+v", files)
	}
	if files[0].Size != 3 {
		t.Errorf("size = %d, want 3", files[0].Size)
	}
}

func TestUploadAndDownload(t *testing.T) {
	f := startS3(t)
	s := open(t)
	path := filepath.Join(t.TempDir(), "résumé 1.txt")
	os.WriteFile(path, []byte("hello"), 0o644)

	var sent int64
	if err := s.Upload(t.Context(), path, func(n int64) { sent = n }); err != nil {
		t.Fatal(err)
	}
	if got := f.objects["drop-test/files/résumé 1.txt"].body; got != "hello" {
		t.Fatalf("uploaded %q", got)
	}
	if sent != 5 {
		t.Errorf("reported %d bytes sent, want 5", sent)
	}

	dir := t.TempDir()
	for _, want := range []string{"résumé 1.txt", "résumé 1 (1).txt", "résumé 1 (2).txt"} {
		got, err := s.Download(t.Context(), "résumé 1.txt", dir, ignore)
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Base(got) != want {
			t.Errorf("saved as %q, want %q", filepath.Base(got), want)
		}
		if data, _ := os.ReadFile(got); string(data) != "hello" {
			t.Errorf("%s contains %q", got, data)
		}
	}
}

func largeFile(t *testing.T) string {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "large.bin"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(partsOver + 1); err != nil {
		t.Fatal(err)
	}
	return f.Name()
}

func TestLargeUpload(t *testing.T) {
	f := startS3(t)
	var sent atomic.Int64
	if err := open(t).Upload(t.Context(), largeFile(t), func(n int64) { sent.Store(max(sent.Load(), n)) }); err != nil {
		t.Fatal(err)
	}
	if got, want := f.objects["drop-test/files/large.bin"].body, fmt.Sprintf("%d bytes in parts", partsOver+1); got != want {
		t.Errorf("uploaded %q, want %q", got, want)
	}
	if sent.Load() != partsOver+1 {
		t.Errorf("reported %d bytes sent", sent.Load())
	}
}

func TestCancelledLargeUploadLeavesNoParts(t *testing.T) {
	f := startS3(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := open(t).Upload(ctx, largeFile(t), func(int64) { cancel() }); err == nil {
		t.Fatal("expected an error")
	}
	if len(f.uploads) != 0 || len(f.objects) != 0 {
		t.Errorf("left behind parts %v and files %v", f.uploads, f.objects)
	}
}

func TestUploadRejectsFolder(t *testing.T) {
	startS3(t)
	if err := open(t).Upload(t.Context(), t.TempDir(), ignore); err == nil {
		t.Fatal("expected an error")
	}
}

func TestDownloadStaysInFolder(t *testing.T) {
	f := startS3(t)
	s := open(t)
	parent := t.TempDir()
	dir := filepath.Join(parent, "downloads")
	os.Mkdir(dir, 0o755)
	for _, name := range []string{"../evil.txt", "sub/evil.txt", "..", ""} {
		f.objects["drop-test/files/"+name] = object{"x", time.Now()}
		if _, err := s.Download(t.Context(), name, dir, ignore); err == nil {
			t.Errorf("%q was saved", name)
		}
	}
	if entries, _ := os.ReadDir(parent); len(entries) != 1 {
		t.Errorf("files written outside the folder: %v", entries)
	}
}

func TestCancelledDownloadLeavesNoFile(t *testing.T) {
	startS3(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		io.WriteString(w, "partial")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	t.Setenv("AWS_ENDPOINT_URL", srv.URL)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dir := t.TempDir()
	if _, err := open(t).Download(ctx, "a.txt", dir, func(int64) { cancel() }); err == nil {
		t.Fatal("expected an error")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("partial file left behind: %v", entries)
	}
}

func TestClip(t *testing.T) {
	startS3(t)
	s := open(t)
	if _, err := s.Clip(t.Context()); err == nil {
		t.Error("expected an error before any text is sent")
	}
	want := "héllo 👋\nline two"
	if err := s.SetClip(t.Context(), want); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Clip(t.Context()); err != nil || got != want {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestDelete(t *testing.T) {
	f := startS3(t)
	f.objects["drop-test/files/a.txt"] = object{"a", time.Now()}
	f.objects["drop-test/files/b.txt"] = object{"b", time.Now()}
	if err := open(t).Delete(t.Context(), "a.txt"); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.objects["drop-test/files/b.txt"]; !ok || len(f.objects) != 1 {
		t.Errorf("left %v", f.objects)
	}
}

func TestMessage(t *testing.T) {
	startS3(t)
	offline := "can't reach AWS, check your connection"
	err := open(t).Upload(t.Context(), filepath.Join(t.TempDir(), "missing.txt"), ignore)
	if got := Message(err); err == nil || got == offline {
		t.Errorf("missing file reported as %q", got)
	}

	t.Setenv("AWS_ENDPOINT_URL", "http://127.0.0.1:1")
	t.Setenv("AWS_MAX_ATTEMPTS", "1")
	if _, err := open(t).Files(t.Context()); Message(err) != offline {
		t.Errorf("no connection reported as %q", Message(err))
	}
}
