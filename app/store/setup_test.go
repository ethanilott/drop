package store

import (
	"reflect"
	"strings"
	"testing"
)

func TestCreateBucket(t *testing.T) {
	f := startS3(t)
	bucket, err := CreateBucket(t.Context(), "", "", "eu-west-1", 30)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(bucket, "drop-") || !f.buckets[bucket] {
		t.Errorf("bucket %q was not created", bucket)
	}
	for setting, want := range map[string]string{
		"create":            "<LocationConstraint>eu-west-1</LocationConstraint>",
		"publicAccessBlock": "<RestrictPublicBuckets>true</RestrictPublicBuckets>",
		"encryption":        "<SSEAlgorithm>AES256</SSEAlgorithm>",
		"lifecycle":         "<Days>30</Days>",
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
			if _, err := CreateBucket(t.Context(), "", "", "us-east-1", 7); err == nil {
				t.Fatal("expected an error")
			}
			if len(f.buckets) != 1 {
				t.Errorf("bucket left behind: %v", f.buckets)
			}
		})
	}
}

func TestCreateBucketName(t *testing.T) {
	f := startS3(t)
	bucket, err := CreateBucket(t.Context(), "", "photos", "us-east-1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if bucket != "drop-photos" || !f.buckets["drop-photos"] {
		t.Errorf("created %q", bucket)
	}
	rules := f.settings["lifecycle"]
	if _, err := CreateBucket(t.Context(), "", "photos", "us-east-1", 7); err == nil {
		t.Error("expected an error for a name that is taken")
	}
	if !f.buckets["drop-photos"] || f.settings["lifecycle"] != rules {
		t.Error("the existing bucket was changed")
	}
}

func TestKeepDays(t *testing.T) {
	f := startS3(t)
	s := open(t)
	if days, ok, err := s.KeepDays(t.Context()); days != 0 || !ok || err != nil {
		t.Errorf("no rules: got %d, %v, %v", days, ok, err)
	}
	for _, want := range []int32{1, 7, 365, 0} {
		if err := s.SetKeepDays(t.Context(), want); err != nil {
			t.Fatal(err)
		}
		if days, ok, err := s.KeepDays(t.Context()); days != want || !ok || err != nil {
			t.Errorf("got %d, %v, %v, want %d", days, ok, err, want)
		}
		rules := f.settings["lifecycle"]
		if !strings.Contains(rules, "<Prefix>files/</Prefix>") || !strings.Contains(rules, "<Prefix>clip.txt</Prefix>") ||
			strings.Count(rules, "<Prefix>") != 2 {
			t.Errorf("rules cover something else: %s", rules)
		}
	}
}

func TestKeepDaysLeavesOtherRulesAlone(t *testing.T) {
	const week = `<Status>Enabled</Status><Expiration><Days>7</Days></Expiration>`
	for _, test := range []struct {
		name, bucket, rules string
		ok                  bool
	}{
		{"bucket made by the CLI stack", "drop-test", `<Rule><ID>x</ID><Filter><Prefix></Prefix></Filter>` + week + `</Rule>`, true},
		{"whole bucket used for other things", "photos", `<Rule><Filter><Prefix></Prefix></Filter>` + week + `</Rule>`, false},
		{"another folder", "drop-test", `<Rule><Filter><Prefix>logs/</Prefix></Filter>` + week + `</Rule>`, false},
		{"tag filter", "drop-test", `<Rule><Filter><Tag><Key>a</Key><Value>b</Value></Tag></Filter>` + week + `</Rule>`, false},
		{"storage class", "drop-test", `<Rule><Filter><Prefix>files/</Prefix></Filter>` + week +
			`<Transition><Days>1</Days><StorageClass>GLACIER</StorageClass></Transition></Rule>`, false},
		{"turned off", "drop-test", `<Rule><Filter><Prefix>files/</Prefix></Filter><Status>Disabled</Status><Expiration><Days>7</Days></Expiration></Rule>`, false},
		{"different times", "drop-test", `<Rule><Filter><Prefix>files/</Prefix></Filter>` + week +
			`</Rule><Rule><Filter><Prefix>clip.txt</Prefix></Filter><Status>Enabled</Status><Expiration><Days>1</Days></Expiration></Rule>`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := startS3(t)
			before := `<LifecycleConfiguration>` + test.rules + `</LifecycleConfiguration>`
			f.settings["lifecycle"] = before
			s, _, err := Open(t.Context(), Config{Bucket: test.bucket, Region: "us-east-1"})
			if err != nil {
				t.Fatal(err)
			}
			days, ok, err := s.KeepDays(t.Context())
			if ok != test.ok || err != nil || ok && days != 7 {
				t.Errorf("got %d, %v, %v", days, ok, err)
			}
			err = s.SetKeepDays(t.Context(), 30)
			if changed := f.settings["lifecycle"] != before; changed != test.ok || (err == nil) != test.ok {
				t.Errorf("changed = %v, error = %v", changed, err)
			}
		})
	}
}

func TestKeepDaysNotAllowed(t *testing.T) {
	f := startS3(t)
	f.fail = "lifecycle"
	if _, ok, err := open(t).KeepDays(t.Context()); ok || err != nil {
		t.Errorf("got %v, %v", ok, err)
	}
}

func TestBuckets(t *testing.T) {
	f := startS3(t)
	f.buckets["photos"] = true
	got, err := Buckets(t.Context(), "")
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
	if c, err := LoadConfig(); err != nil || !reflect.DeepEqual(c, Config{}) {
		t.Errorf("got %+v, %v", c, err)
	}
	want := Config{Account: "work", Bucket: "drop-saved", Region: "eu-west-1", Downloads: "folder", Others: map[string]Place{"default": {"drop-home", "us-east-1"}}}
	if err := want.Save(); err != nil {
		t.Fatal(err)
	}
	if c, err := LoadConfig(); err != nil || !reflect.DeepEqual(c, want) {
		t.Errorf("got %+v, %v", c, err)
	}
}

func TestOpenChoosesBucket(t *testing.T) {
	startS3(t)
	if _, _, err := Open(t.Context(), Config{Downloads: "folder"}); err != ErrNoBucket {
		t.Errorf("got %v, want ErrNoBucket", err)
	}
	t.Setenv("DROP_BUCKET", "drop-test")
	if _, c, err := Open(t.Context(), Config{Downloads: "folder"}); err != nil || c.Bucket != "drop-test" {
		t.Errorf("got %+v, %v", c, err)
	}
	if _, c, err := Open(t.Context(), Config{Bucket: "drop-saved", Region: "us-east-1"}); err != nil || c.Bucket != "drop-saved" {
		t.Errorf("got %+v, %v", c, err)
	}
}
