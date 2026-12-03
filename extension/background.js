// The extension side of chromectl. Chrome starts the native host named below
// when this worker connects, and the open port keeps the worker alive. Every
// message from the host is one request; every request gets exactly one reply
// carrying the same seq.

const HOST = "com.hk9890.chromectl";
const RECONNECT_MS = 2000;
// Every window type that holds a user's tab; a DevTools window would list its
// own page as one. Chrome's window events report only normal and popup
// windows unless asked for more.
const WINDOW_TYPES = ["normal", "popup", "app"];

// focusedAt maps a window id to when the window last got the focus, in
// milliseconds since the epoch. It lives only in memory: a new worker starts
// with it empty, because keeping it would need the storage permission.
const focusedAt = new Map();

chrome.windows.onFocusChanged.addListener(
  (id) => {
    if (id !== chrome.windows.WINDOW_ID_NONE) focusedAt.set(id, Date.now());
  },
  { windowTypes: WINDOW_TYPES },
);
chrome.windows.onRemoved.addListener((id) => focusedAt.delete(id), { windowTypes: WINDOW_TYPES });
// A window that has the focus while the worker starts got it no later than
// the start, so it gets the start time, which any later focus event outranks.
// A window of a Chrome that is in the background stays unknown.
const startedAt = Date.now();
chrome.windows.getLastFocused({ windowTypes: WINDOW_TYPES }).then(
  (w) => {
    if (w.focused && !focusedAt.has(w.id)) focusedAt.set(w.id, startedAt);
  },
  () => {},
);

// profileId returns this profile's id, 8 hex digits, made on the first call
// and kept in IndexedDB: every profile has its own, clearing browsing data
// does not touch an extension's, and it needs no permission.
function profileId() {
  return new Promise((resolve, reject) => {
    const open = indexedDB.open("chromectl", 1);
    open.onupgradeneeded = () => open.result.createObjectStore("profile");
    open.onerror = () => reject(open.error);
    open.onsuccess = () => {
      const db = open.result;
      const tx = db.transaction("profile", "readwrite");
      const store = tx.objectStore("profile");
      let id;
      store.get("id").onsuccess = (e) => {
        id = e.target.result;
        if (!id) {
          id = crypto.getRandomValues(new Uint32Array(1))[0].toString(16).padStart(8, "0");
          store.put(id, "id");
        }
      };
      tx.oncomplete = () => {
        db.close();
        resolve(id);
      };
      // A commit can fail with no request error, as on a full quota; only
      // abort fires then, and the host would wait for ever.
      tx.onabort = () => reject(tx.error ?? new Error("the profile id was not saved"));
    };
  });
}

// tabGroups is chrome.tabGroups, which exists only once a reload has granted
// the permission a newer manifest asks for.
function tabGroups() {
  if (!chrome.tabGroups) {
    throw new Error("the chromectl extension lacks the tabGroups permission: reload it at chrome://extensions");
  }
  return chrome.tabGroups;
}

// groupedTabs reads every group and every tab at once, and files each tab
// under its group's id.
async function groupedTabs() {
  const [groups, tabs] = await Promise.all([tabGroups().query({}), chrome.tabs.query({})]);
  const members = new Map(groups.map((g) => [g.id, []]));
  for (const t of tabs) members.get(t.groupId)?.push(t);
  return { groups, members };
}

const lastAccessed = (tabs) => Math.max(0, ...tabs.map((t) => t.lastAccessed ?? 0));

function mostRecent(tabs) {
  return tabs.reduce((a, b) => ((b.lastAccessed ?? 0) > (a.lastAccessed ?? 0) ? b : a));
}

// pageOf picks the tab of a group to activate: the one at url, else one under
// url, else any. url is read the way Chrome stores a tab's, so
// https://Example.com is at https://example.com/. The boundary keeps
// github.com/o/repo from taking github.com/o/repo-tools for its own page.
function pageOf(tabs, given) {
  let url = given;
  try {
    url = new URL(given).href;
  } catch {}
  const at = tabs.filter((t) => t.url === url);
  const boundary = (rest) => rest !== "" && (url.endsWith("/") || "/?#".includes(rest[0]));
  const under = tabs.filter((t) => t.url?.startsWith(url) && boundary(t.url.slice(url.length)));
  return mostRecent(at.length ? at : under.length ? under : tabs);
}

// groupTitled returns the group titled title with its tabs, the one with the
// most recently accessed tab where several share the title, or undefined.
// fits leaves out the groups whose tabs cannot take part. The titles are
// compared here: tabGroups.query reads a title as a pattern, where * and ?
// are wildcards.
function groupTitled({ groups, members }, title, fits = () => true) {
  const found = groups
    .filter((g) => g.title === title)
    .map((g) => ({ group: g, tabs: members.get(g.id) }))
    .filter((g) => g.tabs.length > 0 && fits(g.tabs));
  if (found.length === 0) return undefined;
  return found.reduce((a, b) => (lastAccessed(b.tabs) > lastAccessed(a.tabs) ? b : a));
}

// newGroup puts tab in a new group of its window and gives the group title.
// No Chrome call creates a titled group at once: where the second call fails,
// the untitled group stays and Chrome's error is the caller's.
async function newGroup(tab, title) {
  const group = await chrome.tabs.group({ tabIds: [tab.id], createProperties: { windowId: tab.windowId } });
  await tabGroups().update(group, { title });
  return group;
}

// raiseGroup raises the group titled title, or creates it with url in
// window, else in the last focused normal window, else in a new one. The
// window is asked for as normal because an --app or popup window cannot hold
// a group, and Chrome's current window can be one.
async function raiseGroup({ title, url, window: windowId }) {
  const found = groupTitled(await groupedTabs(), title);
  if (found) {
    const { group, tabs: inGroup } = found;
    const tab = pageOf(inGroup, url);
    // Activating a tab expands its group only in the horizontal tab strip.
    await tabGroups().update(group.id, { collapsed: false });
    await chrome.tabs.update(tab.id, { active: true });
    await chrome.windows.update(tab.windowId, { focused: true });
    return { id: tab.id, window: tab.windowId, created: false, title: tab.title ?? "" };
  }

  if (!windowId) {
    windowId = await chrome.windows.getLastFocused({ windowTypes: ["normal"] }).then((w) => w.id, () => undefined);
  }
  const tab = windowId
    ? await chrome.tabs.create({ url, windowId, active: true })
    : (await chrome.windows.create({ url, type: "normal", focused: true })).tabs[0];
  await newGroup(tab, title);
  await chrome.windows.update(tab.windowId, { focused: true });
  return { id: tab.id, window: tab.windowId, created: true, title: tab.title ?? "" };
}

// addToGroup puts the tab in the group titled title, or in a new group with
// that title in the tab's window. A tab whose own group has the title stays.
// Chrome cannot move a tab between an incognito window and a normal one, so a
// group on the other side is not a candidate.
async function addToGroup({ id, title }) {
  const [tab, grouped] = await Promise.all([chrome.tabs.get(id), groupedTabs()]);
  if (grouped.groups.find((g) => g.id === tab.groupId)?.title === title) {
    return { id, window: tab.windowId, group: tab.groupId, created: false };
  }
  const found = groupTitled(grouped, title, (tabs) => tabs[0].incognito === tab.incognito);
  if (!found) {
    return { id, window: tab.windowId, group: await newGroup(tab, title), created: true };
  }
  const group = await chrome.tabs.group({ tabIds: [id], groupId: found.group.id });
  return { id, window: found.group.windowId, group, created: false };
}

// Two calls for one title that overlapped would each find no group and each
// create one, so every call that may create a group waits for the one before.
// The cost: a Chrome call that never settles holds every later one until the
// worker restarts. Each ends at the CLI's deadline, and a reload of the
// extension clears it.
let grouping = Promise.resolve();

function inTurn(work) {
  const done = grouping.then(work);
  grouping = done.catch(() => {});
  return done;
}

const commands = {
  async identify() {
    return { profile: await profileId() };
  },

  async list() {
    // One call gives every tab with its window's type, in one snapshot.
    const windows = await chrome.windows.getAll({ populate: true, windowTypes: WINDOW_TYPES });
    return windows.flatMap((w) =>
      w.tabs.map((t) => ({
        id: t.id,
        window: t.windowId,
        group: t.groupId,
        active: t.active,
        windowType: w.type,
        lastAccessed: t.lastAccessed ?? 0,
        windowFocusedAt: focusedAt.get(w.id) ?? 0,
        title: t.title ?? "",
        url: t.url ?? "",
      })),
    );
  },

  async activate({ id }) {
    const tab = await chrome.tabs.update(id, { active: true });
    await chrome.windows.update(tab.windowId, { focused: true });
    return { id: tab.id, window: tab.windowId };
  },

  async open({ url, window: windowId }) {
    const tab = await chrome.tabs.create(
      windowId ? { url, windowId, active: true } : { url, active: true },
    );
    await chrome.windows.update(tab.windowId, { focused: true });
    return { id: tab.id, window: tab.windowId };
  },

  async close({ id }) {
    await chrome.tabs.remove(id);
    return {};
  },

  async groups() {
    const { groups, members } = await groupedTabs();
    return groups.map((g) => ({
      id: g.id,
      window: g.windowId,
      title: g.title ?? "",
      lastAccessed: lastAccessed(members.get(g.id)),
    }));
  },

  async "activate-group"(req) {
    return inTurn(() => raiseGroup(req));
  },

  async "add-to-group"(req) {
    return inTurn(() => addToGroup(req));
  },
};

function connect() {
  const port = chrome.runtime.connectNative(HOST);
  port.onMessage.addListener(async (req) => {
    if (!Object.hasOwn(commands, req.cmd)) {
      port.postMessage({ seq: req.seq, error: `unknown command ${req.cmd}` });
      return;
    }
    try {
      port.postMessage({ seq: req.seq, result: await commands[req.cmd](req) });
    } catch (e) {
      port.postMessage({ seq: req.seq, error: String(e?.message ?? e) });
    }
  });
  port.onDisconnect.addListener(() => {
    console.log("chromectl host gone:", chrome.runtime.lastError?.message);
    setTimeout(connect, RECONNECT_MS);
  });
}

// Chrome starts an MV3 worker at browser start only for a worker that listens
// for onStartup. The listener does nothing: starting the worker runs connect.
chrome.runtime.onStartup.addListener(() => {});

connect();
