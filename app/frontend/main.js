import { Browser, Events } from '/wails/runtime.js';
import * as App from './bindings/github.com/ethanilott/drop/app/app.js';

const KEY_HELP = 'https://docs.aws.amazon.com/IAM/latest/UserGuide/id_credentials_access-keys.html';
const DOWNLOAD_ICON = '<svg viewBox="0 0 24 24"><path d="M12 4v11M7 11l5 5 5-5M5 20h14"/></svg>';
const FOLDER_ICON = '<svg viewBox="0 0 24 24"><path d="M3 18V6h6l2 2.5h10V18z"/></svg>';
const DELETE_ICON = '<svg viewBox="0 0 24 24"><path d="M4 7h16M9.5 7V4h5v3M6.5 7l1 13h9l1-13"/></svg>';
const CANCEL_ICON = '<svg viewBox="0 0 24 24"><path d="M6 6l12 12M18 6L6 18"/></svg>';

const KEEP_DAYS = [1, 7, 30, 90, 365, 0]; // 0 is forever

const $ = (id) => document.getElementById(id);
const screens = ['files', 'login', 'accounts', 'bucket', 'settings'];

let accounts = [];
let files = [];
let transfers = [];
let keepDays = null; // null if Drop can't tell or change it
let refreshError = '';
const saved = new Map(); // file key -> path of its download
let rows = new Map(); // row key -> element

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

async function ask(question, action) {
  const dialog = $('ask');
  if (dialog.open) return false;
  $('ask-text').textContent = question;
  $('ask-yes').textContent = action;
  dialog.returnValue = '';
  dialog.showModal();
  await new Promise((resolve) => { dialog.onclose = resolve; });
  return dialog.returnValue === 'yes';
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

function row(name, detail, ...buttons) {
  const li = document.createElement('li');
  const text = document.createElement('div');
  text.className = 'grow';
  const title = document.createElement('div');
  title.className = 'name';
  title.textContent = title.title = name;
  text.append(title, detail);
  li.append(text, ...buttons);
  return li;
}

function iconButton(icon, label, name, action) {
  const button = document.createElement('button');
  button.className = 'icon';
  button.innerHTML = icon;
  button.title = label;
  button.setAttribute('aria-label', `${label}: ${name}`);
  button.onclick = () => action(button);
  return button;
}

function transferRow({ id, name, size }) {
  const bar = document.createElement('progress');
  bar.max = size || 1;
  bar.value = 0;
  return row(name, bar, iconButton(CANCEL_ICON, 'Cancel', name, () => App.Cancel(id)));
}

const fileKey = (file) => `${file.name} ${file.size} ${file.modified}`;

function fileRow(file) {
  const { name } = file;
  const path = saved.get(fileKey(file));
  const get = path
    ? iconButton(FOLDER_ICON, 'Show in folder', name, (button) => run(button, () => App.ShowInFolder(path)))
    : iconButton(DOWNLOAD_ICON, 'Download', name, (button) => run(button, async () => {
      const path = await App.Download(name, file.size);
      if (path) saved.set(fileKey(file), path);
      render();
    }));
  const remove = iconButton(DELETE_ICON, 'Delete', name, async (button) => {
    if (!await ask(`Delete ${name}?`, 'Delete')) return;
    if (await run(button, () => App.Delete(name))) await refresh();
  });
  return row(name, document.createElement('small'), get, remove);
}

function render() {
  const search = $('search').value.trim().toLowerCase();
  const next = new Map();
  const add = (key, make) => next.set(key, rows.get(key) ?? make()).get(key);
  const addTransfer = (t) => { add(`transfer ${t.id}`, () => transferRow(t)).querySelector('progress').value = t.done; };

  for (const t of transfers) if (t.upload) addTransfer(t);
  for (const file of files) {
    if (!file.name.toLowerCase().includes(search)) continue;
    const download = transfers.find((t) => !t.upload && t.name === file.name);
    if (download) {
      addTransfer(download);
      continue;
    }
    const key = fileKey(file);
    const li = add(`${key} ${saved.get(key)}`, () => fileRow(file));
    li.querySelector('small').textContent = `${size(file.size)} · ${age(file.modified)}`;
  }

  if ([...next.keys()].join('\n') !== [...rows.keys()].join('\n')) {
    // Replacing the rows drops keyboard focus, so put it back.
    const focused = document.activeElement;
    $('list').replaceChildren(...next.values());
    focused.focus({ preventScroll: true });
  }
  rows = next;

  $('empty').hidden = next.size > 0;
  $('empty').textContent = files.length ? 'No matching files.' : 'Drop files here to send them.';
  const total = files.reduce((sum, file) => sum + file.size, 0);
  $('summary').textContent = files.length ? `${files.length} ${files.length === 1 ? 'file' : 'files'}, ${size(total)}` : '';
}

function keepLabel(days) {
  if (days === 0) return 'Forever';
  if (days === 365) return '1 year';
  return days === 1 ? '1 day' : `${days} days`;
}

function fillKeep(select, days) {
  const choices = KEEP_DAYS.includes(days) ? KEEP_DAYS : [days, ...KEEP_DAYS];
  select.replaceChildren(...choices.map((d) => new Option(keepLabel(d), d, false, d === days)));
}

function setKeep(days, unknown = '') {
  keepDays = days;
  $('keep').disabled = days === null;
  if (days === null) $('keep').replaceChildren(new Option(unknown));
  else fillKeep($('keep'), days);
  $('kept').textContent = days === null ? '' : days ? `Kept for ${keepLabel(days)}` : 'Kept forever';
}

async function loadKeep() {
  setKeep(null);
  const [days, ok] = await App.KeepDays();
  setKeep(ok ? days : null, 'Set in AWS');
}

// Shows an error that goes away once the files load again.
function showRefreshError(err) {
  showError(err.message);
  refreshError = $('error').textContent;
}

async function refresh() {
  if ($('files').hidden) return;
  try {
    files = await App.Files();
    render();
    if (refreshError && $('error').textContent === refreshError) {
      showError('');
      await loadKeep();
    }
  } catch (err) {
    showRefreshError(err);
  }
}

async function send(paths) {
  if (!paths?.length) return;
  const existing = await App.Existing(paths);
  if (existing.length) {
    const what = existing.length === 1 ? existing[0] : `${existing.length} files`;
    if (!await ask(`Replace ${what}?`, 'Replace')) return;
  }
  await App.Upload(paths);
}

async function showTrayError() {
  const message = await App.TrayError();
  if (message) showError(message);
}

async function start() {
  try {
    const screen = await App.Screen();
    show(screen);
    if (screen === 'login') openLogin();
    if (screen === 'accounts') await openAccounts();
    if (screen === 'bucket') await openBuckets();
    if (screen === 'files') await Promise.all([refresh(), loadKeep()]);
  } catch (err) {
    show('files');
    showRefreshError(err);
  }
}

// The first login on a computer is saved as the default one, without asking for a name.
function openLogin(first = true) {
  show('login');
  $('login-name').hidden = $('login-back').hidden = first;
  const { name } = $('login-form').elements;
  name.value = first ? 'default' : '';
  if (!first) name.focus();
}

async function showAccount() {
  const [, current] = await App.Accounts();
  for (const el of document.querySelectorAll('.account')) el.textContent = el.title = current;
}

async function openAccounts() {
  const [names, current] = await App.Accounts();
  accounts = names;
  show('accounts');
  $('accounts-back').hidden = !names.includes(current);
  $('account-list').replaceChildren(...names.map((name) =>
    choice(name, (button) => switchTo(button, () => App.UseAccount(name)), name === current && 'In use')));
}

function choice(name, onclick, note) {
  const li = document.createElement('li');
  const button = document.createElement('button');
  const label = document.createElement('span');
  label.className = 'grow name';
  label.textContent = name;
  button.append(label);
  if (note) {
    const small = document.createElement('small');
    small.textContent = note;
    button.append(small);
  }
  button.onclick = () => onclick(button);
  li.append(button);
  return li;
}

async function openBuckets() {
  const current = await App.Bucket();
  await showAccount();
  show('bucket');
  $('bucket-back').hidden = !current;
  $('bucket-title').textContent = 'Choose a bucket';
  $('buckets').replaceChildren();
  $('name-form').hidden = true;
  $('other-bucket').hidden = false;
  fillKeep($('create-form').elements.days, 7);
  try {
    const names = await App.Buckets();
    if (!names.length) $('bucket-title').textContent = 'Create a bucket';
    $('other-bucket').textContent = names.length ? 'Use another bucket' : 'Use an existing bucket';
    $('create-bucket').classList.toggle('primary', !names.length);
    $('buckets').replaceChildren(...names.map((name) =>
      choice(name, (button) => switchTo(button, () => App.UseBucket(name)))));
  } catch (err) {
    // Some access keys can use a bucket but not list them.
    showNameForm();
    showError(err.message);
  }
}

function showNameForm() {
  $('other-bucket').hidden = true;
  $('name-form').hidden = false;
}

// Runs an action that changes the account or bucket, then shows what is in it.
async function switchTo(button, action) {
  if (!await run(button, action)) return;
  files = [];
  await start();
}

function showFolder(path) {
  $('download-folder').textContent = $('download-folder').title = path;
}

async function clip(button, action, done) {
  const label = button.textContent;
  if (!await run(button, action)) return;
  button.textContent = done;
  setTimeout(() => { button.textContent = label; }, 1500);
}

$('send-clip').onclick = (e) => clip(e.currentTarget, App.SendClipboard, 'Sent');
$('get-clip').onclick = (e) => clip(e.currentTarget, App.GetClipboard, 'Copied');
$('search').oninput = render;
$('add').onclick = (e) => run(e.currentTarget, async () => send(await App.ChooseFiles()));

$('open-settings').onclick = (e) => run(e.currentTarget, async () => {
  await showAccount();
  $('bucket-name').textContent = await App.Bucket();
  showFolder(await App.DownloadFolder());
  $('start-at-login').checked = await App.StartsAtLogin();
  show('settings');
  await loadKeep();
});
$('keep').onchange = async (e) => {
  const days = Number(e.currentTarget.value);
  const shorter = (days || Infinity) < (keepDays || Infinity);
  if ((!shorter || await ask(`Files older than ${keepLabel(days)} will be deleted.`, 'Change')) &&
    await run($('keep'), () => App.SetKeepDays(days))) setKeep(days);
  else setKeep(keepDays);
};
$('start-at-login').onchange = async (e) => {
  const box = e.currentTarget;
  if (!await run(box, () => App.SetStartAtLogin(box.checked))) box.checked = !box.checked;
};
$('settings-back').onclick = $('bucket-back').onclick = $('accounts-back').onclick = start;
$('change-bucket').onclick = openBuckets;
for (const button of document.querySelectorAll('.change-account')) button.onclick = () => run(button, openAccounts);
$('add-account').onclick = () => openLogin(false);
$('login-back').onclick = openAccounts;
$('change-folder').onclick = (e) => run(e.currentTarget, async () => showFolder(await App.ChooseDownloadFolder()));

$('other-bucket').onclick = (e) => {
  e.preventDefault();
  showNameForm();
  $('name-form').elements.name.focus();
};

$('key-help').onclick = (e) => {
  e.preventDefault();
  Browser.OpenURL(KEY_HELP);
};
$('login-form').onsubmit = async (e) => {
  e.preventDefault();
  const form = e.currentTarget;
  const { name, id, secret } = form.elements;
  const account = name.value || id.value.trim();
  if (accounts.includes(account) && !await ask(`Replace the access key for ${account}?`, 'Replace')) return;
  await switchTo(e.submitter, async () => {
    await App.Login(account, id.value, secret.value);
    form.reset();
  });
};
$('name-form').onsubmit = (e) => {
  e.preventDefault();
  const { name } = e.currentTarget.elements;
  switchTo(e.submitter, () => App.UseBucket(name.value.trim()));
};
$('create-form').onsubmit = (e) => {
  e.preventDefault();
  const { name, region, days } = e.currentTarget.elements;
  switchTo(e.submitter, () => App.CreateBucket(name.value, region.value, Number(days.value)));
};

Events.On('transfers', (e) => {
  transfers = e.data;
  render();
});
Events.On('files', refresh);
Events.On('dropped', (e) => run($('add'), () => send(e.data)));
Events.On('error', (e) => showError(e.data));

window.addEventListener('focus', refresh);
setInterval(refresh, 10000);

transfers = await App.Transfers();
await start();
Events.On('tray-error', showTrayError);
await showTrayError();
