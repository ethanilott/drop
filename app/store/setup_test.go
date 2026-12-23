package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateBucket(t *testing.T) {
	f := startS3(t)
	c, err := CreateBucket(t.Context(), "eu-west-1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(c.Bucket, "drop-") || !f.buckets[c.Bucket] {
		t.Errorf("bucket %q was not created", c.Bucket)
	}
	for setting, want := range map[string]string{
		"create":            "<LocationConstraint>eu-west-1</LocationConstraint>",
		"publicAccessBlock": "<RestrictPublicBuckets>true</RestrictPublicBuckets>",
		"encryption":        "<SSEAlgorithm>AES256</SSEAlgorithm>",
		"lifecycle":         "<Days>7</Days>",
		"policy":            `"aws:SecureTransport": "false"`,
	} {
		if !strings.Contains(f.settings[setting], want) {
			t.Errorf("%s = %q, want it to contain %q", setting, f.settings[setting], want)
		}
	}
}

func TestCreateBucketCleansUpOnFailure(t *testing.T) {
	for _, setting := range []string{"publicAccessBlock", "encryption", "lifecycle", "policy"} {
		t.Run(setting, func(t *testing.T) {
			f := startS3(t)
			f.fail = setting
			if _, err := CreateBucket(t.Context(), "us-east-1"); err == nil {
				t.Fatal("expected an error")
			}
			if len(f.buckets) != 1 {
				t.Errorf("bucket left behind: %v", f.buckets)
			}
		})
	}
}

func TestBuckets(t *testing.T) {
	f := startS3(t)
	f.buckets["photos"] = true
	got, err := Buckets(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "drop-test" {
		t.Errorf("got %v", got)
	}
}

func TestOpenFindsRegion(t *testing.T) {
	startS3(t)
	_, c, err := Open(t.Context(), Config{Bucket: "drop-test"})
	if err != nil {
		t.Fatal(err)
	}
	if c.Region != "eu-west-1" {
		t.Errorf("region = %q", c.Region)
	}
	if _, _, err := Open(t.Context(), Config{Bucket: "drop-missing"}); err == nil {
		t.Error("expected an error for a missing bucket")
	}
}

func TestConfig(t *testing.T) {
	startS3(t)
	t.Setenv("DROP_BUCKET", "drop-env")
	if c, err := LoadConfig(); err != nil || c.Bucket != "drop-env" {
		t.Errorf("got %+v, %v", c, err)
	}
	want := Config{Bucket: "drop-saved", Region: "eu-west-1"}
	if err := want.Save(); err != nil {
		t.Fatal(err)
	}
	if c, err := LoadConfig(); err != nil || c != want {
		t.Errorf("got %+v, %v", c, err)
	}
}

func TestLogin(t *testing.T) {
	f := startS3(t)
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	path := os.Getenv("AWS_SHARED_CREDENTIALS_FILE")
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte("[work]\naws_access_key_id = W\naws_secret_access_key = W"), 0o600)

	if ok, err := LoggedIn(t.Context()); ok || err != nil {
		t.Fatalf("logged in = %v, %v before saving", ok, err)
	}

	f.badLogin = true
	if err := SaveLogin(t.Context(), "A", "B"); err == nil {
		t.Fatal("saved a key AWS rejected")
	}
	f.badLogin = false
	if err := SaveLogin(t.Context(), " A ", "B\n"); err != nil {
		t.Fatal(err)
	}
	if ok, err := LoggedIn(t.Context()); !ok || err != nil {
		t.Fatalf("logged in = %v, %v after saving", ok, err)
	}

	before, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(before), "[work]\n") {
		t.Errorf("existing profile was changed:\n%s", before)
	}
	if err := SaveLogin(t.Context(), "C", "D"); err == nil {
		t.Error("replaced an existing default login")
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Errorf("credentials changed:\n%s", after)
	}
}

func TestLoggedInReportsBrokenLogin(t *testing.T) {
	startS3(t)
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	path := os.Getenv("AWS_CONFIG_FILE")
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte("[default]\nsso_start_url = https://example.com\nsso_region = us-east-1\nsso_account_id = 1\nsso_role_name = r\n"), 0o600)
	if ok, err := LoggedIn(t.Context()); ok || err == nil {
		t.Errorf("logged in = %v, %v, want an error", ok, err)
	}
}
