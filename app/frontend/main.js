import { Browser, Events } from '/wails/runtime.js';
import * as App from './bindings/github.com/ethanilott/drop/app/app.js';

const KEY_HELP = 'https://docs.aws.amazon.com/IAM/latest/UserGuide/id_credentials_access-keys.html';
const DOWNLOAD_ICON = '<svg viewBox="0 0 24 24"><path d="M12 4v11M7 11l5 5 5-5M5 20h14"/></svg>';
const FOLDER_ICON = '<svg viewBox="0 0 24 24"><path d="M3 18V6h6l2 2.5h10V18z"/></svg>';

const $ = (id) => document.getElementById(id);
const screens = ['files', 'login', 'bucket', 'settings'];

let files = [];
let transfers = [];
let refreshError = '';
const saved = new Map(); // file name and date -> path of its download

function show(screen) {
  for (const id of screens) $(id).hidden = id !== screen;
  showError('');
}

function showError(message) {
  $('error').textContent = message.charAt(0).toUpperCase() + message.slice(1);
  $('error').hidden = !message;
}

// Runs an action from a button, disabling it until the action finishes.
async function run(button, action) {
  showError('');
  button.disabled = true;
  try {
    await action();
    return true;
  } catch (err) {
    showError(err.message);
    return false;
  } finally {
    button.disabled = false;
  }
}

function size(bytes) {
  const units = ['B', 'KB', 'MB', 'GB'];
  let i = 0;
  while (bytes >= 1024 && i < units.length - 1) {
    bytes /= 1024;
    i++;
  }
  return `${bytes.toFixed(i && bytes < 10 ? 1 : 0)} ${units[i]}`;
}

const relative = new Intl.RelativeTimeFormat('en', { numeric: 'auto' });
function age(date) {
  const minutes = Math.round((Date.now() - new Date(date)) / 60000);
  if (minutes < 1) return 'just now';
  if (minutes < 60) return relative.format(-minutes, 'minute');
  if (minutes < 60 * 24) return relative.format(-Math.round(minutes / 60), 'hour');
  return relative.format(-Math.round(minutes / 60 / 24), 'day');
}

function row(name, detail, transfer) {
  const li = document.createElement('li');
  const text = document.createElement('div');
  text.className = 'grow';
  const title = document.createElement('div');
  title.className = 'name';
  title.textContent = title.title = name;
  text.append(title);
  if (transfer) {
    const bar = document.createElement('progress');
    bar.max = transfer.size || 1;
    bar.value = transfer.done;
    text.append(bar);
  } else {
    const small = document.createElement('small');
    small.textContent = detail;
    text.append(small);
  }
  li.append(text);
  return li;
}

function fileRow(file) {
  const transfer = transfers.find((t) => !t.upload && t.name === file.name);
  const li = row(file.name, `${size(file.size)} · ${age(file.modified)}`, transfer);
  if (transfer) return li;

  const key = file.name + file.modified;
  const button = document.createElement('button');
  button.className = 'icon';
  button.innerHTML = saved.has(key) ? FOLDER_ICON : DOWNLOAD_ICON;
  button.title = saved.has(key) ? 'Show in folder' : 'Download';
  button.setAttribute('aria-label', `${button.title}: ${file.name}`);
  button.onclick = () => run(button, async () => {
    if (saved.has(key)) return App.ShowInFolder(saved.get(key));
    saved.set(key, await App.Download(file.name, file.size));
    render();
  });
  li.append(button);
  return li;
}

function render() {
  const uploads = transfers.filter((t) => t.upload);
  $('list').replaceChildren(...uploads.map((t) => row(t.name, '', t)), ...files.map(fileRow));
  $('empty').hidden = uploads.length + files.length > 0;
}

async function refresh() {
  if ($('files').hidden) return;
  try {
    files = await App.Files();
    render();
    if ($('error').textContent === refreshError) showError('');
  } catch (err) {
    showError(err.message);
    refreshError = $('error').textContent;
  }
}

async function start() {
  try {
    const screen = await App.Screen();
    show(screen);
    if (screen === 'bucket') await openBuckets();
    if (screen === 'files') await refresh();
  } catch (err) {
    show('files');
    showError(err.message);
  }
}

async function openBuckets() {
  const current = await App.Bucket();
  show('bucket');
  $('bucket-back').hidden = !current;
  $('bucket-title').textContent = 'Choose a bucket';
  $('buckets').replaceChildren();
  $('name-form').hidden = true;
  try {
    const names = await App.Buckets();
    if (!names.length) $('bucket-title').textContent = 'Create a bucket';
    $('create-bucket').classList.toggle('primary', !names.length);
    $('buckets').replaceChildren(...names.map((name) => {
      const li = document.createElement('li');
      const button = document.createElement('button');
      button.textContent = name;
      button.onclick = () => useBucket(button, () => App.UseBucket(name));
      li.append(button);
      return li;
    }));
  } catch (err) {
    // Some access keys can use a bucket but not list them, so allow typing its name.
    $('name-form').hidden = false;
    showError(err.message);
  }
}

async function useBucket(button, action) {
  if (!await run(button, action)) return;
  files = [];
  await start();
}

async function clip(button, action, done) {
  const label = button.textContent;
  if (!await run(button, action)) return;
  button.textContent = done;
  setTimeout(() => { button.textContent = label; }, 1500);
}

$('send-clip').onclick = (e) => clip(e.currentTarget, App.SendClipboard, 'Sent');
$('get-clip').onclick = (e) => clip(e.currentTarget, App.GetClipboard, 'Copied');
$('add').onclick = (e) => run(e.currentTarget, App.AddFiles);

$('open-settings').onclick = (e) => run(e.currentTarget, async () => {
  $('bucket-name').textContent = await App.Bucket();
  $('start-at-login').checked = await App.StartsAtLogin();
  show('settings');
});
$('start-at-login').onchange = async (e) => {
  const box = e.currentTarget;
  if (!await run(box, () => App.SetStartAtLogin(box.checked))) box.checked = !box.checked;
};
$('settings-back').onclick = $('bucket-back').onclick = start;
$('change-bucket').onclick = openBuckets;

$('key-help').onclick = (e) => {
  e.preventDefault();
  Browser.OpenURL(KEY_HELP);
};
$('login-form').onsubmit = async (e) => {
  e.preventDefault();
  const form = e.currentTarget;
  const { id, secret } = form.elements;
  if (!await run(e.submitter, () => App.Login(id.value, secret.value))) return;
  form.reset();
  await start();
};
$('name-form').onsubmit = (e) => {
  e.preventDefault();
  const { name } = e.currentTarget.elements;
  useBucket(e.submitter, () => App.UseBucket(name.value.trim()));
};
$('create-form').onsubmit = (e) => {
  e.preventDefault();
  const { region } = e.currentTarget.elements;
  useBucket(e.submitter, () => App.CreateBucket(region.value));
};

Events.On('transfers', (e) => {
  transfers = e.data;
  render();
});
Events.On('files', refresh);
Events.On('error', (e) => showError(e.data));

window.addEventListener('focus', refresh);
setInterval(refresh, 10000);

transfers = await App.Transfers();
await start();
