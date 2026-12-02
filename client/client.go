package client

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// Values can be baked in at build time with -ldflags "-X ...".
// Environment variables take precedence when set.
var (
	endpoint  string
	region    string
	accessKey string
	secretKey string
)

const (
	defaultEndpoint = "https://kr.object.ncloudstorage.com"
	defaultRegion   = "kr-standard"
)

// s3API is the subset of the S3 client this tool uses, so tests can swap in a fake.
type s3API interface {
	ListBuckets(ctx context.Context, in *s3.ListBucketsInput, opts ...func(*s3.Options)) (*s3.ListBucketsOutput, error)
	ListObjectsV2(ctx context.Context, in *s3.ListObjectsV2Input, opts ...func(*s3.Options)) (*s3.ListObjectsV2Output, error)
	PutObject(ctx context.Context, in *s3.PutObjectInput, opts ...func(*s3.Options)) (*s3.PutObjectOutput, error)
}

type ObjectClient struct {
	S3Client   s3API
	NumWorkers int
	BreakPoint int
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func NewObjectClient() (*ObjectClient, error) {
	ep := envOr("NCP_ENDPOINT", endpoint)
	if ep == "" {
		ep = defaultEndpoint
	}
	rg := envOr("NCP_REGION", region)
	if rg == "" {
		rg = defaultRegion
	}
	ak := envOr("NCP_ACCESS_KEY", accessKey)
	sk := envOr("NCP_SECRET_KEY", secretKey)
	if ak == "" || sk == "" {
		return nil, errors.New("access key is not set: export NCP_ACCESS_KEY and NCP_SECRET_KEY")
	}

	cfg := aws.Config{
		Credentials: credentials.NewStaticCredentialsProvider(ak, sk, ""),
		Region:      rg,
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(ep)
		o.UsePathStyle = true
	})
	return &ObjectClient{S3Client: client, NumWorkers: 1}, nil
}

func (client *ObjectClient) ListBuckets() (string, error) {
	result, err := client.S3Client.ListBuckets(context.TODO(), &s3.ListBucketsInput{})
	if err != nil {
		return "", err
	}
	var results []string
	for _, bucket := range result.Buckets {
		results = append(results, aws.ToString(bucket.Name))
	}
	return strings.Join(results, "\n"), nil
}

// uploadable reports whether the file is one of the types this tool uploads.
func uploadable(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".pdf", ".xml":
		return true
	}
	return false
}

func contentTypeFor(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".pdf":
		return "application/pdf"
	case ".xml":
		return "application/xml"
	}
	return "application/octet-stream"
}

func objectKey(s3Folder, name string) string {
	s3Folder = strings.Trim(s3Folder, "/")
	if s3Folder == "" {
		return name
	}
	return s3Folder + "/" + name
}

func listPrefix(s3Folder string) string {
	s3Folder = strings.Trim(s3Folder, "/")
	if s3Folder == "" {
		return ""
	}
	return s3Folder + "/"
}

// UploadResult is what one upload run did.
type UploadResult struct {
	Total    int
	Uploaded int
	Failed   int
}

func (r UploadResult) String() string {
	if r.Failed > 0 {
		return fmt.Sprintf("Uploaded %d of %d files, %d failed (see log above).", r.Uploaded, r.Total, r.Failed)
	}
	return fmt.Sprintf("🚀 Uploaded all %d files.", r.Uploaded)
}

// UploadFiles uploads the PDF and XML files in localDir to bucket/s3Folder
// with NumWorkers goroutines. The first BreakPoint uploadable files (in
// directory order) are skipped, so a run that stopped partway can resume.
func (client *ObjectClient) UploadFiles(bucket, s3Folder, localDir string) (UploadResult, error) {
	if bucket == "" {
		return UploadResult{}, errors.New("please select a bucket first (use <bucket>)")
	}
	workers := client.NumWorkers
	if workers < 1 {
		workers = 1
	}

	entries, err := os.ReadDir(localDir)
	if err != nil {
		return UploadResult{}, err
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && uploadable(e.Name()) {
			files = append(files, e.Name())
		}
	}
	if client.BreakPoint > 0 {
		if client.BreakPoint >= len(files) {
			files = nil
		} else {
			files = files[client.BreakPoint:]
		}
	}

	enableANSI()
	total := len(files)
	fmt.Printf("Files to upload: %d\n", total)

	var uploaded, failed atomic.Int64
	workerDone := make([]atomic.Int64, workers)
	var mu sync.Mutex
	current := make([]string, workers)

	stop := make(chan struct{})
	progressDone := make(chan struct{})
	go func() {
		defer close(progressDone)
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		spin := []string{"|", "/", "-", "\\"}
		for i := 0; ; i = (i + 1) % len(spin) {
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
			fmt.Printf("\rUploading... %s %d/%d\n", spin[i], uploaded.Load()+failed.Load(), total)
			mu.Lock()
			for w := 0; w < workers; w++ {
				fmt.Printf("\rWorker#%d: %d uploaded, now %s\033[K\n", w, workerDone[w].Load(), current[w])
			}
			mu.Unlock()
			fmt.Printf("\033[%dA", workers+1)
		}
	}()

	jobs := make(chan string)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for name := range jobs {
				mu.Lock()
				current[w] = name
				mu.Unlock()
				if err := client.upload(bucket, s3Folder, filepath.Join(localDir, name)); err != nil {
					failed.Add(1)
					fmt.Fprintf(os.Stderr, "\n[worker %d] failed to upload %s: %v\n", w, name, err)
					continue
				}
				uploaded.Add(1)
				workerDone[w].Add(1)
			}
		}(w)
	}

	for _, name := range files {
		jobs <- name
	}
	close(jobs)
	wg.Wait()
	close(stop)
	<-progressDone
	fmt.Printf("\033[%dB\n", workers+1)

	return UploadResult{Total: total, Uploaded: int(uploaded.Load()), Failed: int(failed.Load())}, nil
}

func (client *ObjectClient) upload(bucket, s3Folder, filePath string) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()

	name := filepath.Base(filePath)
	_, err = client.S3Client.PutObject(context.TODO(), &s3.PutObjectInput{
		Bucket:      aws.String(bucket),
		Key:         aws.String(objectKey(s3Folder, name)),
		Body:        f,
		ContentType: aws.String(contentTypeFor(name)),
	})
	return err
}

// List returns up to 1,000 objects under the folder.
func (client *ObjectClient) List(bucket, folder string) (string, error) {
	if bucket == "" {
		return "", errors.New("please select a bucket first (use <bucket>)")
	}
	resp, err := client.S3Client.ListObjectsV2(context.TODO(), &s3.ListObjectsV2Input{
		Bucket: aws.String(bucket),
		Prefix: aws.String(listPrefix(folder)),
	})
	if err != nil {
		return "", err
	}
	var lines []string
	for _, obj := range resp.Contents {
		lines = append(lines, fmt.Sprintf("📂 %s | 🕒 %s", aws.ToString(obj.Key), aws.ToTime(obj.LastModified).Format(time.RFC3339)))
	}
	if len(lines) == 0 {
		return "(empty)", nil
	}
	return strings.Join(lines, "\n"), nil
}

// Count pages through every object under the folder.
func (client *ObjectClient) Count(bucket, folder string) (string, error) {
	if bucket == "" {
		return "", errors.New("please select a bucket first (use <bucket>)")
	}
	objects, err := client.listAll(bucket, folder)
	if err != nil {
		return "", err
	}
	out := fmt.Sprintf("Bucket: %s, Dir: %s, Total count: %d", bucket, folder, len(objects))
	if n := len(objects); n > 0 {
		last := objects[n-1]
		out += fmt.Sprintf("\nLast key: %s (%s)", aws.ToString(last.Key), aws.ToTime(last.LastModified).Format(time.RFC3339))
	}
	return out, nil
}

func (client *ObjectClient) listAll(bucket, folder string) ([]types.Object, error) {
	var all []types.Object
	var token *string
	for {
		resp, err := client.S3Client.ListObjectsV2(context.TODO(), &s3.ListObjectsV2Input{
			Bucket:            aws.String(bucket),
			Prefix:            aws.String(listPrefix(folder)),
			ContinuationToken: token,
		})
		if err != nil {
			return nil, err
		}
		all = append(all, resp.Contents...)
		if !aws.ToBool(resp.IsTruncated) {
			return all, nil
		}
		token = resp.NextContinuationToken
	}
}
