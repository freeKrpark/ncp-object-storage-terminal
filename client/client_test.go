package client

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

type fakeS3 struct {
	mu      sync.Mutex
	puts    map[string]string // key -> content type
	failKey string
	pages   [][]types.Object
}

func (f *fakeS3) ListBuckets(context.Context, *s3.ListBucketsInput, ...func(*s3.Options)) (*s3.ListBucketsOutput, error) {
	return &s3.ListBucketsOutput{Buckets: []types.Bucket{{Name: aws.String("a")}, {Name: aws.String("b")}}}, nil
}

func (f *fakeS3) ListObjectsV2(_ context.Context, in *s3.ListObjectsV2Input, _ ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	page := 0
	if in.ContinuationToken != nil {
		page = len(aws.ToString(in.ContinuationToken))
	}
	out := &s3.ListObjectsV2Output{Contents: f.pages[page], IsTruncated: aws.Bool(page < len(f.pages)-1)}
	if page < len(f.pages)-1 {
		out.NextContinuationToken = aws.String(strings.Repeat("x", page+1))
	}
	return out, nil
}

func (f *fakeS3) PutObject(_ context.Context, in *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	if _, err := io.Copy(io.Discard, in.Body); err != nil {
		return nil, err
	}
	key := aws.ToString(in.Key)
	if key == f.failKey {
		return nil, errors.New("boom")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.puts == nil {
		f.puts = map[string]string{}
	}
	f.puts[key] = aws.ToString(in.ContentType)
	return &s3.PutObjectOutput{}, nil
}

func writeFiles(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(n), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "sub.pdf"), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestContentType(t *testing.T) {
	tests := map[string]string{
		"a.pdf": "application/pdf",
		"a.PDF": "application/pdf",
		"a.xml": "application/xml",
		"a.XML": "application/xml",
		"a.txt": "application/octet-stream",
	}
	for name, want := range tests {
		if got := contentTypeFor(name); got != want {
			t.Errorf("contentTypeFor(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestObjectKeyAndPrefix(t *testing.T) {
	tests := []struct{ folder, key, prefix string }{
		{"", "f.pdf", ""},
		{"docs", "docs/f.pdf", "docs/"},
		{"/docs/", "docs/f.pdf", "docs/"},
		{"a/b", "a/b/f.pdf", "a/b/"},
	}
	for _, tt := range tests {
		if got := objectKey(tt.folder, "f.pdf"); got != tt.key {
			t.Errorf("objectKey(%q) = %q, want %q", tt.folder, got, tt.key)
		}
		if got := listPrefix(tt.folder); got != tt.prefix {
			t.Errorf("listPrefix(%q) = %q, want %q", tt.folder, got, tt.prefix)
		}
	}
}

func TestUploadFiles(t *testing.T) {
	dir := writeFiles(t, "1.pdf", "2.xml", "3.XML", "4.txt", "5.pdf")

	tests := []struct {
		name       string
		workers    int
		breakPoint int
		failKey    string
		want       UploadResult
		wantKeys   []string
	}{
		{"all files, many workers", 4, 0, "", UploadResult{4, 4, 0}, []string{"in/1.pdf", "in/2.xml", "in/3.XML", "in/5.pdf"}},
		{"resume from breakpoint", 2, 2, "", UploadResult{2, 2, 0}, []string{"in/3.XML", "in/5.pdf"}},
		{"breakpoint past the end", 1, 10, "", UploadResult{0, 0, 0}, nil},
		{"one failure is counted", 3, 0, "in/2.xml", UploadResult{4, 3, 1}, []string{"in/1.pdf", "in/3.XML", "in/5.pdf"}},
		{"zero workers falls back to one", 0, 0, "", UploadResult{4, 4, 0}, []string{"in/1.pdf", "in/2.xml", "in/3.XML", "in/5.pdf"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeS3{failKey: tt.failKey}
			c := &ObjectClient{S3Client: fake, NumWorkers: tt.workers, BreakPoint: tt.breakPoint}
			got, err := c.UploadFiles("bucket", "in", dir)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("result = %+v, want %+v", got, tt.want)
			}
			if k := keys(fake.puts); strings.Join(k, ",") != strings.Join(tt.wantKeys, ",") {
				t.Errorf("uploaded keys = %v, want %v", k, tt.wantKeys)
			}
			if ct, ok := fake.puts["in/3.XML"]; ok && ct != "application/xml" {
				t.Errorf("content type of 3.XML = %q", ct)
			}
		})
	}
}

func TestUploadFilesNeedsBucket(t *testing.T) {
	c := &ObjectClient{S3Client: &fakeS3{}, NumWorkers: 1}
	if _, err := c.UploadFiles("", "", t.TempDir()); err == nil {
		t.Fatal("expected an error without a bucket")
	}
}

func TestCountPagesAndEmpty(t *testing.T) {
	obj := func(k string) types.Object { return types.Object{Key: aws.String(k)} }
	c := &ObjectClient{S3Client: &fakeS3{pages: [][]types.Object{{obj("a"), obj("b")}, {obj("c")}}}}
	got, err := c.Count("bucket", "dir")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "Total count: 3") || !strings.Contains(got, "Last key: c") {
		t.Errorf("Count = %q", got)
	}

	empty := &ObjectClient{S3Client: &fakeS3{pages: [][]types.Object{nil}}}
	got, err = empty.Count("bucket", "dir")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "Total count: 0") {
		t.Errorf("empty Count = %q", got)
	}
}
