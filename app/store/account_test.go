package store

import (
	"crypto/sha1"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// startAccounts is startS3 with AWS files instead of keys in the environment.
func startAccounts(t *testing.T, config, credentials string) *fakeS3 {
	f := startS3(t)
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	os.MkdirAll(filepath.Dir(configFile()), 0o700)
	for path, text := range map[string]string{configFile(): config, credentialsFile(): credentials} {
		if text != "" {
			if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return f
}

func saved(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(credentialsFile())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

const ssoProfile = "[profile work]\nsso_session = corp\nsso_account_id = 1\nsso_role_name = r\n[sso-session corp]\nsso_region = us-east-1\nsso_start_url = https://example.com\n"

func TestAccounts(t *testing.T) {
	startAccounts(t, ssoProfile+`
[default]
region = eu-west-1
[profile region-only]
region = eu-west-1
[profile role]
role_arn = arn:aws:iam::1:role/x
source_profile = home
[ profile tool ] # comment
  credential_process = tool
[ignored]
role_arn = arn:aws:iam::1:role/x
`, "[home]\r\naws_access_key_id = A\r\naws_secret_access_key = B\r\n")
	got, err := Accounts()
	if want := []string{"home", "role", "tool", "work"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, %v, want %v", got, err, want)
	}

	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	if got, _ := Accounts(); len(got) != 5 || got[0] != envAccount {
		t.Errorf("got %v with a key in the environment", got)
	}
}

func TestNoAccounts(t *testing.T) {
	startAccounts(t, "", "")
	if got, err := Accounts(); err != nil || got == nil || len(got) != 0 {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestSwitchAccount(t *testing.T) {
	startAccounts(t, "", "")
	t.Setenv("DROP_BUCKET", "drop-default")
	c := Config{Downloads: "folder"}

	c.SwitchAccount("default")
	if c.Account != "" || c.bucket() != "drop-default" {
		t.Errorf("choosing the account in use changed it: %+v", c)
	}
	c.SwitchAccount("work")
	if c.AccountName() != "work" || c.bucket() != "" {
		t.Errorf("another account uses DROP_BUCKET: %+v", c)
	}
	c.Bucket, c.Region = "drop-work", "eu-west-1"
	c.SwitchAccount("default")
	if c.AccountName() != "default" || c.bucket() != "drop-default" {
		t.Errorf("got %+v after switching back", c)
	}
	c.SwitchAccount("work")
	want := Config{Account: "work", Bucket: "drop-work", Region: "eu-west-1", Downloads: "folder", Others: map[string]Place{"default": {"drop-default", ""}}}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("got %+v, want %+v", c, want)
	}
}

func TestSwitchFromEnvironmentKeys(t *testing.T) {
	startS3(t)
	c := Config{Bucket: "drop-env"}
	c.SwitchAccount("work")
	c.SwitchAccount(envAccount)
	if c.Account != "" || c.Bucket != "drop-env" {
		t.Errorf("got %+v", c)
	}
}

func TestAccountIsUsed(t *testing.T) {
	startAccounts(t, "[profile work]\nregion = eu-west-1\n", "[work]\naws_access_key_id = W\naws_secret_access_key = W\n[default]\naws_access_key_id = D\naws_secret_access_key = D\n")
	t.Setenv("AWS_ACCESS_KEY_ID", "E")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "E")
	for account, want := range map[string]string{"work": "W", "default": "D", "": "E"} {
		cfg, err := loadAWS(t.Context(), account, "")
		if err != nil {
			t.Fatal(err)
		}
		if got, err := cfg.Credentials.Retrieve(t.Context()); err != nil || got.AccessKeyID != want {
			t.Errorf("account %q uses key %q, %v, want %q", account, got.AccessKeyID, err, want)
		}
	}
	if _, err := loadAWS(t.Context(), "gone", ""); Message(err) != "there is no AWS account named gone on this computer" {
		t.Errorf("got %q for a missing account", Message(err))
	}
}

func TestSaveLogin(t *testing.T) {
	f := startAccounts(t, "", "")
	if ok, err := LoggedIn(t.Context(), ""); ok || err != nil {
		t.Fatalf("logged in = %v, %v before saving", ok, err)
	}
	f.badLogin = true
	if err := SaveLogin(t.Context(), "default", "A", "B"); err == nil {
		t.Fatal("saved a key AWS rejected")
	}
	if err := CheckLogin(t.Context(), ""); err == nil {
		t.Error("a login AWS rejects passed the check")
	}
	f.badLogin = false
	if err := SaveLogin(t.Context(), "default", " A ", "B\n"); err != nil {
		t.Fatal(err)
	}
	if ok, err := LoggedIn(t.Context(), ""); !ok || err != nil {
		t.Fatalf("logged in = %v, %v after saving", ok, err)
	}
	if err := SaveLogin(t.Context(), "work", "C", "D"); err != nil {
		t.Fatal(err)
	}
	if err := SaveLogin(t.Context(), "default", "E", "F"); err != nil {
		t.Fatal(err)
	}
	want := "[default]\naws_access_key_id = E\naws_secret_access_key = F\n\n[work]\naws_access_key_id = C\naws_secret_access_key = D\n"
	if got := saved(t); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(credentialsFile()), "credentials-*")); len(left) > 0 {
		t.Errorf("left %v behind", left)
	}
}

func TestSaveLoginRefuses(t *testing.T) {
	before := "[home]\naws_access_key_id = A\naws_secret_access_key = B\n"
	startAccounts(t, ssoProfile, before)
	for _, name := range []string{"work", "", "a b", "a]\n[home", envAccount} {
		if err := SaveLogin(t.Context(), name, "C", "D"); err == nil {
			t.Errorf("saved a key as %q", name)
		}
	}
	if got := saved(t); got != before {
		t.Errorf("credentials changed:\n%s", got)
	}
}

func TestSetKey(t *testing.T) {
	const key = "aws_access_key_id = I\naws_secret_access_key = S\n"
	for _, test := range []struct{ name, file, want string }{
		{"empty", "", "[work]\n" + key},
		{"no newline at end", "[a]\nx = 1", "[a]\nx = 1\n\n[work]\n" + key},
		{"replaced, with the old session token", "# note\n[work]\naws_access_key_id=1\nAWS_SECRET_ACCESS_KEY = 2\n  aws_session_token = 3\nregion = r\n\n[workshop]\naws_access_key_id = 4\n",
			"# note\n[work]\n" + key + "region = r\n\n[workshop]\naws_access_key_id = 4\n"},
		{"header without newline", "[work]", "[work]\n" + key},
		{"Windows lines", "[a]\r\nx = 1\r\n[work]\r\naws_access_key_id = 1\r\n", "[a]\r\nx = 1\r\n[work]\n" + key},
		{"commented out", "#[work]\n#aws_access_key_id = 1\n", "#[work]\n#aws_access_key_id = 1\n\n[work]\n" + key},
	} {
		if got := setKey(test.file, "work", "I", "S"); got != test.want {
			t.Errorf("%s: got:\n%s\nwant:\n%s", test.name, got, test.want)
		}
	}
}

func TestSaveLoginFollowsLink(t *testing.T) {
	startAccounts(t, "", "")
	target := filepath.Join(t.TempDir(), "real")
	os.WriteFile(target, []byte("[a]\nx = 1\n"), 0o600)
	if err := os.Symlink(target, credentialsFile()); err != nil {
		t.Skip(err) // Windows only allows links in developer mode
	}
	if err := SaveLogin(t.Context(), "work", "C", "D"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(target); !strings.Contains(string(data), "[work]") {
		t.Errorf("linked file not changed:\n%s", data)
	}
}

func TestBrowserSignIn(t *testing.T) {
	startAccounts(t, ssoProfile+"[profile admin]\nrole_arn = arn:aws:iam::1:role/x\nsource_profile = work\n[profile console]\nlogin_session = x\n", "")
	want := "can't sign in to work. If the sign-in has expired, run: aws sso login --profile work"
	for account, want := range map[string]string{
		"work":    want,
		"admin":   want,
		"console": "can't sign in to console. If the sign-in has expired, run: aws login --profile console",
	} {
		if ok, err := LoggedIn(t.Context(), account); ok || err == nil || Message(err) != want {
			t.Errorf("%s: logged in = %v, %q", account, ok, err)
		}
	}

	// The app keeps a store open for days, so the sign-in can expire while in use.
	s, _, err := Open(t.Context(), Config{Account: "work", Bucket: "drop-test", Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Files(t.Context()); err == nil || Message(err) != want {
		t.Errorf("got %q", err)
	}

	home, _ := os.UserHomeDir()
	token := filepath.Join(home, ".aws", "sso", "cache", fmt.Sprintf("%x.json", sha1.Sum([]byte("corp"))))
	os.MkdirAll(filepath.Dir(token), 0o700)
	os.WriteFile(token, fmt.Appendf(nil, `{"accessToken":"x","expiresAt":%q}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339)), 0o600)
	s, _, err = Open(t.Context(), Config{Account: "work", Bucket: "drop-test", Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Files(t.Context()); err != nil {
		t.Errorf("still failing after signing in: %v", err)
	}
}

func TestMFAAccount(t *testing.T) {
	startAccounts(t, "[profile mfa]\nrole_arn = arn:aws:iam::1:role/x\nsource_profile = home\nmfa_serial = arn:aws:iam::1:mfa/x\n", "[home]\naws_access_key_id = A\naws_secret_access_key = B\n")
	if _, err := LoggedIn(t.Context(), "mfa"); Message(err) != "accounts that ask for an MFA code aren't supported" {
		t.Errorf("got %q", err)
	}
}
