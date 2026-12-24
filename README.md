# drop

Moves files and clipboard text between computers through a private S3 bucket, or keeps files there as storage. There is a desktop app for Windows, macOS and Linux, and a CLI.

## How it works

- Everything goes through one S3 bucket in your AWS account. In buckets that Drop creates, public access is blocked, objects are encrypted with S3-managed keys and non-TLS requests are rejected.
- Files and clipboard text are deleted after 7 days by default. The app can change this, or keep them forever.
- The app and the CLI talk to S3 directly, using the AWS logins on the computer. There is no server.
- `app/` is the desktop app, written in Go with [Wails](https://wails.io). `cli/drop.js` is the CLI, written in Node. They store objects under the same names, so both see the same files and clipboard text.
- `infra/` is an AWS CDK stack that creates the bucket for CLI-only setups. The app can also create one.

## Desktop app

### Install

Download the file for your system from [Releases](https://github.com/ethanilott/drop/releases):

- Windows: `Drop-<version>-setup.exe`
- macOS: `Drop-<version>.dmg`
- Linux: `drop.deb` or `drop.rpm`

The builds are not signed, so Windows and macOS show a warning the first time. On Windows, choose More info, then Run anyway. On macOS, allow the app under System Settings > Privacy & Security.

### Setup

On first launch the app uses the default AWS login on the computer. If there isn't one, choose another AWS profile or enter an access key. Then choose a bucket or create one. New buckets can have a name, a region and a time to keep files.

Any bucket in the account can be used, not only ones made by Drop. Drop only uses `files/` and `clip.txt` in it and doesn't change its access settings.

On other computers, log in to the same AWS account and choose the same bucket.

### Accounts

The AWS account setting lists the AWS profiles on the computer. Drop goes back to the bucket last used with each one. With more than one account, the window title and tray notifications name the one in use.

- Access keys added in the app are saved as profiles in `~/.aws/credentials`, in plain text like the AWS CLI does. The first key on a computer is saved as `default`. After that, a key added without a name is saved under its key ID. Using the name of an existing key replaces it.
- Profiles that sign in through the browser are set up with the AWS CLI. When the sign-in expires, the app shows the command to renew it.
- The CLI doesn't follow this setting. It uses the default login or `AWS_PROFILE`.

This policy lets a key use one bucket and nothing else in the AWS account:

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": ["s3:ListBucket", "s3:GetLifecycleConfiguration"],
      "Resource": "arn:aws:s3:::BUCKET"
    },
    {
      "Effect": "Allow",
      "Action": ["s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload"],
      "Resource": ["arn:aws:s3:::BUCKET/files/*", "arn:aws:s3:::BUCKET/clip.txt"]
    }
  ]
}
```

That key can't list buckets, so choose Use another bucket and enter the name. To let it change how long files are kept, add `s3:PutLifecycleConfiguration` to the first list.

### Usage

- Drop files on the window, or choose Add, to send them. The app asks before replacing a file with the same name.
- Each file has buttons to download and delete it. Running transfers can be cancelled.
- Send clipboard uploads the clipboard text. Get clipboard copies the uploaded text to the clipboard.
- Closing the window keeps the app in the tray. The tray menu can also send and get the clipboard, and quit the app.
- Settings has the AWS account, the bucket, how long it keeps files, the download folder and an option to start at login.

"Keep files for" is a lifecycle rule on the bucket, so it applies to every computer and to the CLI. If the bucket has rules that Drop didn't make, it shows "Set in AWS" and can only be changed there.

### Build

Needs Go and the Wails CLI. Packaging on Windows also needs [NSIS](https://nsis.sourceforge.io) on the PATH. Linux needs the GTK 4 and WebKitGTK 6 development packages.

```sh
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0
cd app
wails3 task build     # app
wails3 task package   # installer or package for the current system
```

The output goes to `app/bin`. Pushing a `v*` tag builds all three systems and publishes a release.

## CLI

### Setup

Needs Node 20+ and AWS credentials (`aws configure`). Every machine must use the same region as the bucket.

```sh
npm install
npx cdk bootstrap   # once per account/region
npm run deploy      # prints the BucketName output
npm link            # puts `drop` on your PATH
```

If the bucket already exists, run only `npm install` and `npm link`.

Set the bucket name on each machine:

```sh
setx DROP_BUCKET <BucketName>     # Windows, then open a new terminal
export DROP_BUCKET=<BucketName>   # macOS/Linux
```

The app also uses `DROP_BUCKET` if no bucket has been chosen in it.

### Usage

```sh
drop push <file...>   # upload files
drop ls               # list files
drop pull [name]      # download a file, the newest if no name is given
drop clip             # upload clipboard text
drop paste            # copy the uploaded text to the clipboard
```

`pull` won't overwrite an existing local file.

## Tests

```sh
npm test                    # CDK assertion tests
npx cdk synth --quiet       # check the stack synthesizes
cd app && go test ./store   # app tests against a fake S3 server
```

## Limits

- AWS profiles that ask for an MFA code aren't supported.
- The CLI can't upload files over 5 GB. The app can, and the CLI can download them.
- Folders aren't supported; zip them first.
- The CLI replaces a file with the same name without asking.
- S3 removes expired files once a day, so they can stay a day or two longer than set.
- For a bucket made with `npm run deploy`, a later deploy that changes its lifecycle rule resets how long files are kept.
- The Linux packages need GTK 4 and WebKitGTK 6. Some GNOME desktops need an extension to show tray icons.
