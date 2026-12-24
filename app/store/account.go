package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/ec2/imds"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go/middleware"
)

// envAccount stands for access keys set in the environment, which have no name.
const envAccount = "AWS_ACCESS_KEY_ID"

var (
	sectionLine = regexp.MustCompile(`^\s*\[\s*([^\]]+?)\s*\]`)
	keyLine     = regexp.MustCompile(`(?i)^\s*aws_(access_key_id|secret_access_key|session_token|account_id)\s*=`)
	newName     = regexp.MustCompile(`^[\w.@+-]+$`)

	// A profile with one of these can log in. Others only hold settings like a region.
	loginSettings = []string{"aws_access_key_id", "credential_process", "login_session", "role_arn", "sso_session", "sso_start_url"}
)

// loginError is a login problem worded for the user.
type loginError string

func (e loginError) Error() string { return string(e) }

func configFile() string {
	return cmp.Or(os.Getenv("AWS_CONFIG_FILE"), config.DefaultSharedConfigFilename())
}

func credentialsFile() string {
	return cmp.Or(os.Getenv("AWS_SHARED_CREDENTIALS_FILE"), config.DefaultSharedCredentialsFilename())
}

// profiles returns the names of the settings in each AWS profile. The SDK can
// load a profile but not list them.
func profiles() (map[string][]string, error) {
	found := map[string][]string{}
	for path, prefix := range map[string]string{configFile(): "profile ", credentialsFile(): ""} {
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		name := ""
		for line := range strings.Lines(string(data)) {
			if m := sectionLine.FindStringSubmatch(line); m != nil {
				var ok bool
				if name, ok = strings.CutPrefix(m[1], prefix); !ok && name != "default" {
					name = ""
				}
			} else if setting, _, ok := strings.Cut(line, "="); ok && name != "" {
				found[name] = append(found[name], strings.ToLower(strings.TrimSpace(setting)))
			}
		}
	}
	return found, nil
}

func canLogin(settings []string) bool {
	return slices.ContainsFunc(settings, func(s string) bool { return slices.Contains(loginSettings, s) })
}

// Accounts lists the AWS logins on this computer, by profile name.
func Accounts() ([]string, error) {
	all, err := profiles()
	if err != nil {
		return nil, err
	}
	names := []string{}
	for name, settings := range all {
		if canLogin(settings) {
			names = append(names, name)
		}
	}
	if env, err := config.NewEnvConfig(); err == nil && env.Credentials.HasKeys() {
		names = append(names, envAccount)
	}
	slices.Sort(names)
	return names, nil
}

// loadAWS uses the default login if account is empty.
func loadAWS(ctx context.Context, account, region string) (aws.Config, error) {
	cfg, err := config.LoadDefaultConfig(ctx,
		config.WithSharedConfigProfile(account),
		config.WithRegion(region),
		// Without this, a computer with no AWS login waits on the EC2 metadata service.
		config.WithEC2IMDSClientEnableState(imds.ClientDisabled),
	)
	if err != nil {
		if _, ok := errors.AsType[config.AssumeRoleTokenProviderNotSetError](err); ok {
			err = loginError("accounts that ask for an MFA code aren't supported")
		} else if missing, ok := errors.AsType[config.SharedConfigProfileNotExistError](err); ok {
			err = loginError("there is no AWS account named " + missing.Profile + " on this computer")
		}
		return cfg, err
	}
	cfg.Region = cmp.Or(cfg.Region, defaultRegion)
	cfg.APIOptions = append(cfg.APIOptions, func(stack *middleware.Stack) error {
		return stack.Initialize.Add(middleware.InitializeMiddlewareFunc("SignInError",
			func(ctx context.Context, in middleware.InitializeInput, next middleware.InitializeHandler) (middleware.InitializeOutput, middleware.Metadata, error) {
				out, metadata, err := next.HandleInitialize(ctx, in)
				if err != nil {
					err = signInError(ctx, cfg, err)
				}
				return out, metadata, err
			}), middleware.Before)
	})
	return cfg, nil
}

func sharedConfig(cfg aws.Config) config.SharedConfig {
	for _, source := range cfg.ConfigSources {
		if p, ok := source.(config.SharedConfig); ok {
			return p
		}
	}
	return config.SharedConfig{}
}

// signInError replaces err if it comes from a browser sign-in, which only the
// AWS CLI can renew.
func signInError(ctx context.Context, cfg aws.Config, err error) error {
	p := sharedConfig(cfg)
	for p.Source != nil {
		p = *p.Source
	}
	command := "aws sso login"
	if p.LoginSession != "" {
		command = "aws login"
	} else if p.SSOSessionName == "" && p.SSOStartURL == "" {
		return err
	}
	if _, login := cfg.Credentials.Retrieve(ctx); login == nil || offline(login) {
		return err
	}
	return loginError(fmt.Sprintf("can't sign in to %s. If the sign-in has expired, run: %s --profile %[1]s", p.Profile, command))
}

// LoggedIn reports whether this computer has the login. It returns an error
// if it does but it can't be used, such as an expired SSO session.
func LoggedIn(ctx context.Context, account string) (bool, error) {
	cfg, err := loadAWS(ctx, account, "")
	if err != nil {
		return false, err
	}
	_, err = cfg.Credentials.Retrieve(ctx)
	if err == nil {
		return true, nil
	}
	p := sharedConfig(cfg)
	if p.Credentials.HasKeys() || p.CredentialProcess != "" || p.SSOSessionName != "" ||
		p.SSOStartURL != "" || p.RoleARN != "" || p.LoginSession != "" {
		return false, signInError(ctx, cfg, err)
	}
	return false, nil
}

// CheckLogin asks AWS whether the login works.
func CheckLogin(ctx context.Context, account string) error {
	cfg, err := loadAWS(ctx, account, "")
	if err != nil {
		return err
	}
	_, err = sts.NewFromConfig(cfg).GetCallerIdentity(ctx, nil)
	return err
}

// SaveLogin checks an access key with AWS and saves it under name, replacing
// the key that name has.
func SaveLogin(ctx context.Context, name, id, secret string) error {
	id, secret = strings.TrimSpace(id), strings.TrimSpace(secret)
	if id == "" || secret == "" {
		return errors.New("enter both the access key ID and the secret access key")
	}
	if !newName.MatchString(name) || name == envAccount {
		return errors.New("use letters, numbers and . _ - + @ in the name")
	}
	all, err := profiles()
	if err != nil {
		return err
	}
	if settings := all[name]; canLogin(settings) && !slices.Contains(settings, "aws_access_key_id") {
		return fmt.Errorf("the login for %s isn't an access key, choose another name", name)
	}

	cfg, err := loadAWS(ctx, "", "")
	if err != nil {
		return err
	}
	cfg.Credentials = credentials.NewStaticCredentialsProvider(id, secret, "")
	if _, err := sts.NewFromConfig(cfg).GetCallerIdentity(ctx, nil); err != nil {
		return err
	}

	path := credentialsFile()
	// Replacing a link itself would leave the file it points to unchanged.
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	existing, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return replaceFile(path, setKey(string(existing), name, id, secret))
}

// setKey returns the text of a credentials file with the key for name added or
// replaced, and everything else as it was.
func setKey(file, name, id, secret string) string {
	key := fmt.Sprintf("aws_access_key_id = %s\naws_secret_access_key = %s\n", id, secret)
	var out strings.Builder
	inside, found := false, false
	for line := range strings.Lines(file) {
		if m := sectionLine.FindStringSubmatch(line); m != nil {
			inside = m[1] == name
			if inside {
				found = true
				line = strings.TrimRight(line, "\r\n") + "\n" + key
			}
		} else if inside && keyLine.MatchString(line) {
			continue
		}
		out.WriteString(line)
	}
	if found {
		return out.String()
	}
	if file != "" {
		if !strings.HasSuffix(file, "\n") {
			out.WriteString("\n")
		}
		out.WriteString("\n")
	}
	return out.String() + "[" + name + "]\n" + key
}

// replaceFile writes a new file and then swaps it in, so a full disk can't lose
// the keys already saved.
func replaceFile(path, text string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "credentials-*") // only readable by this user
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}
