package store

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/ec2/imds"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

const (
	bucketPrefix  = "drop-"
	defaultRegion = "us-east-1"
	expireDays    = 7
)

// Config is the bucket this computer uses.
type Config struct {
	Bucket string `json:"bucket"`
	Region string `json:"region"`
}

func configPath() (string, error) {
	dir, err := os.UserConfigDir()
	return filepath.Join(dir, "drop", "config.json"), err
}

// LoadConfig returns the saved bucket, or DROP_BUCKET if none is saved.
func LoadConfig() (Config, error) {
	c := Config{Bucket: os.Getenv("DROP_BUCKET")}
	path, err := configPath()
	if err != nil {
		return c, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(data, &c)
}

func (c Config) Save() error {
	path, err := configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func loadAWS(ctx context.Context, region string) (aws.Config, error) {
	cfg, err := config.LoadDefaultConfig(ctx,
		config.WithRegion(region),
		// Without this, a computer with no AWS login waits on the EC2 metadata service.
		config.WithEC2IMDSClientEnableState(imds.ClientDisabled),
	)
	cfg.Region = cmp.Or(cfg.Region, defaultRegion)
	return cfg, err
}

// Open connects to a bucket, looking up its region if c doesn't have one.
func Open(ctx context.Context, c Config) (*Store, Config, error) {
	cfg, err := loadAWS(ctx, c.Region)
	if err != nil {
		return nil, c, err
	}
	if c.Region == "" {
		if c.Region, err = bucketRegion(ctx, s3.NewFromConfig(cfg), c.Bucket); err != nil {
			return nil, c, err
		}
		cfg.Region = c.Region
	}
	return &Store{client: s3.NewFromConfig(cfg), bucket: c.Bucket}, c, nil
}

func bucketRegion(ctx context.Context, client *s3.Client, bucket string) (string, error) {
	out, err := client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: &bucket})
	if err == nil {
		return cmp.Or(aws.ToString(out.BucketRegion), client.Options().Region), nil
	}
	// S3 names the right region even when it refuses the request.
	if res, ok := errors.AsType[*awshttp.ResponseError](err); ok {
		if region := res.Response.Header.Get("x-amz-bucket-region"); region != "" {
			return region, nil
		}
		if res.HTTPStatusCode() == 404 {
			return "", fmt.Errorf("there is no bucket named %s", bucket)
		}
	}
	return "", err
}

// Buckets lists the names of buckets made for Drop in this AWS account.
func Buckets(ctx context.Context) ([]string, error) {
	cfg, err := loadAWS(ctx, "")
	if err != nil {
		return nil, err
	}
	out, err := s3.NewFromConfig(cfg).ListBuckets(ctx, &s3.ListBucketsInput{Prefix: aws.String(bucketPrefix)})
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, b := range out.Buckets {
		names = append(names, *b.Name)
	}
	return names, nil
}

// CreateBucket makes a bucket with the same settings as infra/stack.js.
func CreateBucket(ctx context.Context, region string) (Config, error) {
	c := Config{Bucket: bucketPrefix + strings.ToLower(rand.Text()), Region: region}
	cfg, err := loadAWS(ctx, region)
	if err != nil {
		return c, err
	}
	client := s3.NewFromConfig(cfg)

	in := &s3.CreateBucketInput{Bucket: &c.Bucket}
	// us-east-1 is the default and S3 rejects it as an explicit location.
	if region != defaultRegion {
		in.CreateBucketConfiguration = &types.CreateBucketConfiguration{
			LocationConstraint: types.BucketLocationConstraint(region),
		}
	}
	if _, err := client.CreateBucket(ctx, in); err != nil {
		return c, err
	}
	if err := secureBucket(ctx, client, c.Bucket); err != nil {
		client.DeleteBucket(context.WithoutCancel(ctx), &s3.DeleteBucketInput{Bucket: &c.Bucket})
		return c, err
	}
	return c, nil
}

func secureBucket(ctx context.Context, client *s3.Client, bucket string) error {
	_, err := client.PutPublicAccessBlock(ctx, &s3.PutPublicAccessBlockInput{
		Bucket: &bucket,
		PublicAccessBlockConfiguration: &types.PublicAccessBlockConfiguration{
			BlockPublicAcls:       aws.Bool(true),
			BlockPublicPolicy:     aws.Bool(true),
			IgnorePublicAcls:      aws.Bool(true),
			RestrictPublicBuckets: aws.Bool(true),
		},
	})
	if err != nil {
		return err
	}

	_, err = client.PutBucketEncryption(ctx, &s3.PutBucketEncryptionInput{
		Bucket: &bucket,
		ServerSideEncryptionConfiguration: &types.ServerSideEncryptionConfiguration{
			Rules: []types.ServerSideEncryptionRule{{
				ApplyServerSideEncryptionByDefault: &types.ServerSideEncryptionByDefault{
					SSEAlgorithm: types.ServerSideEncryptionAes256,
				},
			}},
		},
	})
	if err != nil {
		return err
	}

	_, err = client.PutBucketLifecycleConfiguration(ctx, &s3.PutBucketLifecycleConfigurationInput{
		Bucket: &bucket,
		LifecycleConfiguration: &types.BucketLifecycleConfiguration{
			Rules: []types.LifecycleRule{{
				Status:     types.ExpirationStatusEnabled,
				Filter:     &types.LifecycleRuleFilter{Prefix: aws.String("")},
				Expiration: &types.LifecycleExpiration{Days: aws.Int32(expireDays)},
			}},
		},
	})
	if err != nil {
		return err
	}

	_, err = client.PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{
		Bucket: &bucket,
		Policy: aws.String(fmt.Sprintf(`{
			"Version": "2012-10-17",
			"Statement": [{
				"Effect": "Deny",
				"Principal": {"AWS": "*"},
				"Action": "s3:*",
				"Resource": ["arn:aws:s3:::%[1]s", "arn:aws:s3:::%[1]s/*"],
				"Condition": {"Bool": {"aws:SecureTransport": "false"}}
			}]
		}`, bucket)),
	})
	return err
}

// LoggedIn reports whether this computer has an AWS login. It returns an error
// if there is one but it can't be used, such as an expired SSO session.
func LoggedIn(ctx context.Context) (bool, error) {
	cfg, err := loadAWS(ctx, "")
	if err != nil {
		return false, err
	}
	_, err = cfg.Credentials.Retrieve(ctx)
	if err == nil {
		return true, nil
	}

	for _, source := range cfg.ConfigSources {
		p, ok := source.(config.SharedConfig)
		if ok && (p.Credentials.HasKeys() || p.CredentialProcess != "" || p.SSOSessionName != "" ||
			p.SSOStartURL != "" || p.RoleARN != "" || p.LoginSession != "") {
			return false, err
		}
	}
	return false, nil
}

var defaultSection = regexp.MustCompile(`(?m)^\s*\[\s*default\s*\]`)

// SaveLogin checks an access key with AWS and saves it as the default login.
func SaveLogin(ctx context.Context, id, secret string) error {
	id, secret = strings.TrimSpace(id), strings.TrimSpace(secret)
	if id == "" || secret == "" {
		return errors.New("enter both the access key ID and the secret access key")
	}
	cfg, err := loadAWS(ctx, "")
	if err != nil {
		return err
	}
	cfg.Credentials = credentials.NewStaticCredentialsProvider(id, secret, "")
	if _, err := sts.NewFromConfig(cfg).GetCallerIdentity(ctx, nil); err != nil {
		return err
	}

	path := cmp.Or(os.Getenv("AWS_SHARED_CREDENTIALS_FILE"), config.DefaultSharedCredentialsFilename())
	existing, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if defaultSection.Match(existing) {
		return fmt.Errorf("%s already has a default login", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if len(existing) > 0 {
		fmt.Fprintln(f)
	}
	_, err = fmt.Fprintf(f, "[default]\naws_access_key_id = %s\naws_secret_access_key = %s\n", id, secret)
	return errors.Join(err, f.Close())
}
