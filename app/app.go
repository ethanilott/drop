package main

import (
	"cmp"
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/ethanilott/drop/app/store"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

// App has the methods the window calls.
type App struct {
	app      *application.App
	ctx      context.Context
	work     sync.WaitGroup
	notifier *notifications.NotificationService // nil if the system has none

	mu        sync.Mutex
	store     *store.Store
	bucket    string
	transfers []*Transfer
	lastID    int
	trayError string
}

// Transfer is a file being uploaded or downloaded.
type Transfer struct {
	ID     int    `json:"id"`
	Name   string `json:"name"`
	Upload bool   `json:"upload"`
	Done   int64  `json:"done"`
	Size   int64  `json:"size"`

	ctx    context.Context
	cancel context.CancelFunc
}

var errNoLogin = errors.New("not connected to AWS")

func (a *App) ServiceStartup(ctx context.Context, options application.ServiceOptions) error {
	a.ctx = ctx
	// Not registered as a service of its own, because failing to start would
	// then stop the whole app.
	notifier := notifications.New()
	if err := notifier.ServiceStartup(ctx, options); err != nil {
		log.Print(err)
		return nil
	}
	a.notifier = notifier
	return nil
}

// ServiceShutdown waits for cancelled downloads to remove their partial files.
func (a *App) ServiceShutdown() error {
	a.work.Wait()
	return nil
}

func (a *App) openWindow() {
	if w, ok := a.app.Window.GetByName("main"); ok {
		w.Show()
		w.UnMinimise()
		w.Focus()
		return
	}

	background := application.NewRGB(255, 255, 255)
	if a.app.Env.IsDarkMode() {
		background = application.NewRGB(28, 28, 30)
	}
	w := a.app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "main",
		Title:            a.title(),
		Width:            420,
		Height:           560,
		MinWidth:         360,
		MinHeight:        400,
		BackgroundColour: background,
		EnableFileDrop:   true,
	})
	w.OnWindowEvent(events.Common.WindowFilesDropped, func(e *application.WindowEvent) {
		a.app.Event.Emit("dropped", e.Context().DroppedFiles())
	})
}

// namedAccount returns the account in use if it could be mixed up with others,
// or an empty string.
func (a *App) namedAccount() string {
	names, current, err := a.Accounts()
	if err != nil || len(names) < 2 {
		return ""
	}
	return current
}

func (a *App) title() string {
	if name := a.namedAccount(); name != "" {
		return "Drop - " + name
	}
	return "Drop"
}

// fromTray runs a tray action and says when it is done, as in "Clipboard sent"
// or "Clipboard sent to work". If it fails it opens the window, since that is
// where setup and errors are shown.
func (a *App) fromTray(action func() error, done, preposition string) {
	if err := action(); err != nil {
		a.mu.Lock()
		a.trayError = err.Error()
		a.mu.Unlock()
		a.openWindow()
		a.app.Event.Emit("tray-error")
		return
	}
	if a.notifier == nil {
		return
	}
	if name := a.namedAccount(); name != "" {
		done += " " + preposition + " " + name
	}
	// macOS asks the user the first time.
	if ok, err := a.notifier.RequestNotificationAuthorization(); err != nil || !ok {
		return
	}
	err := a.notifier.SendNotification(notifications.NotificationOptions{
		ID:    "clipboard",
		Title: done,
		Sound: &notifications.NotificationSound{Silent: true},
	})
	if err != nil {
		log.Print(err)
	}
}

// TrayError returns the last tray error once. The window asks for it because it
// may have just been opened, too late to be sent it.
func (a *App) TrayError() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	err := a.trayError
	a.trayError = ""
	return err
}

func (a *App) connect() (*store.Store, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.store != nil {
		return a.store, nil
	}
	c, err := store.LoadConfig()
	if err != nil {
		return nil, err
	}
	ok, err := store.LoggedIn(a.ctx, c.Account)
	if err != nil {
		return nil, short(err)
	}
	if !ok {
		return nil, errNoLogin
	}
	s, c, err := store.Open(a.ctx, c)
	if err == store.ErrNoBucket {
		return nil, err
	}
	if err != nil {
		return nil, short(err)
	}
	a.store, a.bucket = s, c.Bucket
	return s, nil
}

func short(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(store.Message(err))
}

// Screen returns which screen to show: "login", "accounts", "bucket" or "files".
func (a *App) Screen() (string, error) {
	_, err := a.connect()
	switch err {
	case errNoLogin:
		if names, err := store.Accounts(); err == nil && len(names) > 0 {
			return "accounts", nil
		}
		return "login", nil
	case store.ErrNoBucket:
		return "bucket", nil
	}
	return "files", err
}

// Accounts returns the AWS logins on this computer and the one in use.
func (a *App) Accounts() (names []string, current string, err error) {
	c, err := store.LoadConfig()
	if err != nil {
		return nil, "", err
	}
	names, err = store.Accounts()
	return names, c.AccountName(), err
}

func (a *App) UseAccount(name string) error {
	c, err := store.LoadConfig()
	if err != nil {
		return err
	}
	c.SwitchAccount(name)
	if err := store.CheckLogin(a.ctx, c.Account); err != nil {
		return short(err)
	}
	if err := c.Save(); err != nil {
		return err
	}
	a.mu.Lock()
	a.store, a.bucket = nil, ""
	a.mu.Unlock()
	if w, ok := a.app.Window.GetByName("main"); ok {
		w.SetTitle(a.title())
	}
	return nil
}

// Login saves an access key and switches to it.
func (a *App) Login(name, id, secret string) error {
	if err := store.SaveLogin(a.ctx, name, id, secret); err != nil {
		return short(err)
	}
	return a.UseAccount(name)
}

func (a *App) Buckets() ([]string, error) {
	c, err := store.LoadConfig()
	if err != nil {
		return nil, err
	}
	names, err := store.Buckets(a.ctx, c.Account)
	return names, short(err)
}

func (a *App) UseBucket(name string) error {
	return a.use(name, "")
}

func (a *App) use(bucket, region string) error {
	c, err := store.LoadConfig()
	if err != nil {
		return err
	}
	c.Bucket, c.Region = bucket, region
	s, c, err := store.Open(a.ctx, c)
	if err != nil {
		return short(err)
	}
	if _, err := s.Files(a.ctx); err != nil {
		return short(err)
	}
	if err := c.Save(); err != nil {
		return err
	}
	a.mu.Lock()
	a.store, a.bucket = s, c.Bucket
	a.mu.Unlock()
	return nil
}

func (a *App) CreateBucket(name, region string, days int32) error {
	c, err := store.LoadConfig()
	if err != nil {
		return err
	}
	bucket, err := store.CreateBucket(a.ctx, c.Account, name, region, days)
	if err != nil {
		return short(err)
	}
	return a.use(bucket, region)
}

func (a *App) Bucket() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.bucket
}

func (a *App) KeepDays() (days int32, ok bool, err error) {
	s, err := a.connect()
	if err != nil {
		return 0, false, err
	}
	days, ok, err = s.KeepDays(a.ctx)
	return days, ok, short(err)
}

func (a *App) SetKeepDays(days int32) error {
	s, err := a.connect()
	if err != nil {
		return err
	}
	return short(s.SetKeepDays(a.ctx, days))
}

func (a *App) StartsAtLogin() (bool, error) {
	return a.app.Autostart.IsEnabled()
}

func (a *App) SetStartAtLogin(on bool) error {
	if on {
		return a.app.Autostart.EnableWithOptions(application.AutostartOptions{Arguments: []string{backgroundArg}})
	}
	return a.app.Autostart.Disable()
}

func (a *App) SendClipboard() error {
	s, err := a.connect()
	if err != nil {
		return err
	}
	text, ok := a.app.Clipboard.Text()
	if !ok || text == "" {
		return errors.New("there is no text on the clipboard")
	}
	return short(s.SetClip(a.ctx, text))
}

func (a *App) GetClipboard() error {
	s, err := a.connect()
	if err != nil {
		return err
	}
	text, err := s.Clip(a.ctx)
	if err != nil {
		return short(err)
	}
	if !a.app.Clipboard.SetText(text) {
		return errors.New("couldn't write to the clipboard")
	}
	return nil
}

func (a *App) Files() ([]store.File, error) {
	s, err := a.connect()
	if err != nil {
		return nil, err
	}
	files, err := s.Files(a.ctx)
	return files, short(err)
}

func (a *App) ChooseFiles() ([]string, error) {
	dialog := a.app.Dialog.OpenFile().CanChooseFiles(true)
	if w, ok := a.app.Window.GetByName("main"); ok {
		dialog.AttachToWindow(w)
	}
	paths, err := dialog.PromptForMultipleSelection()
	if cancelled(err) {
		return nil, nil
	}
	return paths, err
}

// cancelled reports whether a file dialog was closed without choosing. Wails
// returns an error for that on Windows only, and doesn't export it.
func cancelled(err error) bool {
	return err != nil && err.Error() == "cancelled by user"
}

// Existing returns the names of paths that would replace another file.
func (a *App) Existing(paths []string) ([]string, error) {
	files, err := a.Files()
	if err != nil {
		return nil, err
	}
	taken := map[string]bool{}
	for _, f := range files {
		taken[f.Name] = true
	}
	names := []string{}
	for _, path := range paths {
		name := filepath.Base(path)
		if taken[name] {
			names = append(names, name)
		}
		taken[name] = true
	}
	return names, nil
}

// Upload sends files in the background, so it carries on if the window closes.
func (a *App) Upload(paths []string) {
	a.work.Go(func() {
		s, err := a.connect()
		if err != nil {
			a.app.Event.Emit("error", err.Error())
			return
		}
		var queue []*Transfer
		for _, path := range paths {
			t := &Transfer{Name: filepath.Base(path), Upload: true}
			if info, err := os.Stat(path); err == nil {
				t.Size = info.Size()
			}
			queue = append(queue, t)
		}
		a.start(queue...)
		for i, path := range paths {
			t := queue[i]
			err := s.Upload(t.ctx, path, a.progress(t))
			if err != nil && t.ctx.Err() == nil {
				a.app.Event.Emit("error", "couldn't send "+t.Name+": "+store.Message(err))
			}
			a.Cancel(t.ID)
			a.app.Event.Emit("files")
		}
	})
}

func (a *App) DownloadFolder() (string, error) {
	c, err := store.LoadConfig()
	return cmp.Or(c.Downloads, application.Path(application.PathDownload)), err
}

// ChooseDownloadFolder asks for a folder and returns the one now in use.
func (a *App) ChooseDownloadFolder() (string, error) {
	current, err := a.DownloadFolder()
	if err != nil {
		return "", err
	}
	dialog := a.app.Dialog.OpenFile().CanChooseDirectories(true).CanChooseFiles(false)
	if w, ok := a.app.Window.GetByName("main"); ok {
		dialog.AttachToWindow(w)
	}
	path, err := dialog.PromptForSingleSelection()
	if cancelled(err) || err == nil && path == "" {
		return current, nil
	}
	if err != nil {
		return "", err
	}
	c, err := store.LoadConfig()
	if err != nil {
		return "", err
	}
	c.Downloads = path
	return path, c.Save()
}

// Download saves a file to the download folder and returns its path, which is
// empty if the download was cancelled.
func (a *App) Download(name string, size int64) (string, error) {
	a.work.Add(1)
	defer a.work.Done()
	s, err := a.connect()
	if err != nil {
		return "", err
	}
	dir, err := a.DownloadFolder()
	if err != nil {
		return "", err
	}
	t := &Transfer{Name: name, Size: size}
	a.start(t)
	defer a.Cancel(t.ID)
	path, err := s.Download(t.ctx, name, dir, a.progress(t))
	if err != nil && t.ctx.Err() != nil {
		return "", nil
	}
	return path, short(err)
}

func (a *App) Delete(name string) error {
	s, err := a.connect()
	if err != nil {
		return err
	}
	return short(s.Delete(a.ctx, name))
}

func (a *App) ShowInFolder(path string) error {
	return a.app.Env.OpenFileManager(path, true)
}

func (a *App) Transfers() []Transfer {
	a.mu.Lock()
	defer a.mu.Unlock()
	list := []Transfer{}
	for _, t := range a.transfers {
		list = append(list, *t)
	}
	return list
}

func (a *App) start(transfers ...*Transfer) {
	a.mu.Lock()
	for _, t := range transfers {
		a.lastID++
		t.ID = a.lastID
		t.ctx, t.cancel = context.WithCancel(a.ctx)
	}
	a.transfers = append(a.transfers, transfers...)
	a.mu.Unlock()
	a.app.Event.Emit("transfers", a.Transfers())
}

// Cancel removes a transfer from the list, stopping it if it is still running.
func (a *App) Cancel(id int) {
	a.mu.Lock()
	a.transfers = slices.DeleteFunc(a.transfers, func(t *Transfer) bool {
		if t.ID != id {
			return false
		}
		t.cancel()
		return true
	})
	a.mu.Unlock()
	a.app.Event.Emit("transfers", a.Transfers())
}

func (a *App) progress(t *Transfer) func(int64) {
	var last time.Time
	return func(done int64) {
		a.mu.Lock()
		t.Done = done
		due := time.Since(last) > 100*time.Millisecond
		if due {
			last = time.Now()
		}
		a.mu.Unlock()
		if due {
			a.app.Event.Emit("transfers", a.Transfers())
		}
	}
}
