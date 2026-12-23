# drop

Moves files and clipboard text between computers through a private S3 bucket. There is a desktop app for Windows, macOS and Linux, and a CLI.

## How it works

- Everything goes through one S3 bucket in your AWS account. Public access is blocked, objects are encrypted with S3-managed keys, non-TLS requests are rejected, and objects expire after 7 days.
- The app and the CLI talk to S3 directly, using the local AWS credentials. There is no server.
- `app/` is the desktop app, written in Go with [Wails](https://wails.io). `cli/drop.js` is the CLI, written in Node. They store objects under the same names, so both see the same files and clipboard text.
- `infra/` is an AWS CDK stack that creates the bucket for CLI-only setups. The app can create one with the same settings.

## Desktop app

### Install

Download the file for your system from [Releases](https://github.com/ethanilott/drop/releases):

- Windows: `Drop-<version>-setup.exe`
- macOS: `Drop-<version>.dmg`
- Linux: `drop.deb` or `drop.rpm`

The builds are not signed, so Windows and macOS show a warning the first time. On Windows, choose More info, then Run anyway. On macOS, allow the app under System Settings > Privacy & Security.

### Setup

On first launch the app uses the default AWS login on the computer. If there isn't one, it asks for an access key and saves it to `~/.aws/credentials`. Then choose an existing bucket or create a new one.

On other computers, log in to the same AWS account and choose the same bucket.

### Usage

- Drop files on the window, or choose Add, to send them.
- The download button saves a file to the Downloads folder.
- Send clipboard uploads the clipboard text. Get clipboard copies the uploaded text to the clipboard.
- Closing the window keeps the app in the tray. The tray menu can also send and get the clipboard, and quit the app.
- Settings has the bucket and an option to start at login.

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

- Files over 5 GB need a multipart upload, which neither the app nor the CLI does.
- Folders aren't supported; zip them first.
- Sending a file with an existing name replaces it.
- The Linux packages need GTK 4 and WebKitGTK 6. Some GNOME desktops need an extension to show tray icons.
