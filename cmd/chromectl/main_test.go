package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hk9890/chromectl/internal/client"
	"github.com/hk9890/chromectl/internal/hostd"
	"github.com/hk9890/chromectl/internal/native"
	"github.com/hk9890/chromectl/internal/proto"
)

// starts gives each host a later start than the one before, as two host
// processes have.
var starts atomic.Int64

// runtimeDir points XDG_RUNTIME_DIR at a fresh directory short enough for a
// host's socket path, and returns the socket directory in it.
func runtimeDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "cc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("XDG_RUNTIME_DIR", dir)
	return filepath.Join(dir, "chromectl")
}

// startHost runs a host for profile whose extension holds tabs, answers
// every other command with the tab or window it was given, and sends each
// request to got.
func startHost(t *testing.T, profile, browser string, browserPID int, tabs []proto.Tab, got chan<- proto.Request) {
	t.Helper()
	startHostWithGroups(t, profile, browser, browserPID, tabs, nil, got)
}

// startHostWithGroups is startHost whose extension also holds groups.
func startHostWithGroups(t *testing.T, profile, browser string, browserPID int, tabs []proto.Tab, groups []proto.Group, got chan<- proto.Request) {
	t.Helper()
	sockets := runtimeSockets()
	toHost, fromExt := io.Pipe()
	fromHost, toExt := io.Pipe()
	ran := make(chan error, 1)
	go func() {
		ran <- hostd.Run(toHost, toExt, sockets, hostd.Self{Browser: browser, BrowserPID: browserPID, Start: starts.Add(1)})
	}()
	go func() {
		for {
			var req proto.Request
			if err := native.Read(fromHost, &req); err != nil {
				return
			}
			var result any
			switch {
			case req.Cmd == "identify" && profile == "":
				// An extension older than the binary.
				_ = native.Write(fromExt, map[string]any{"seq": req.Seq, "error": "unknown command identify"})
				continue
			case req.Cmd == "identify":
				result = proto.Identity{Profile: profile}
			case req.Cmd == "list":
				result = tabs
			case req.Cmd == "groups":
				result = groups
			case req.Cmd == "add-to-group":
				got <- req
				result = proto.Grouped{ID: req.Tab, Window: 2, Group: 7, Created: true}
			default:
				got <- req
				result = proto.Tab{ID: 900 + req.Tab, Window: max(req.Window, 1)}
			}
			if err := native.Write(fromExt, map[string]any{"seq": req.Seq, "result": result}); err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = fromExt.Close()
		_ = toExt.Close()
		<-ran
	})
	for start := time.Now(); ; time.Sleep(time.Millisecond) {
		hs, _ := client.Hosts(sockets)
		for _, h := range hs {
			if h.Profile == profile && h.BrowserPID == browserPID {
				return
			}
		}
		if time.Since(start) > 2*time.Second {
			t.Fatal("host never put its socket in place")
		}
	}
}

func runtimeSockets() string {
	dir, _ := client.SocketDir()
	return dir
}

func TestParseIDReadsTheFormTabListPrints(t *testing.T) {
	if profile, id, err := parseID("tab", "3f9a12bc:812"); err != nil || profile != "3f9a12bc" || id != 812 {
		t.Fatalf("parseID = %q, %d, %v", profile, id, err)
	}
	for _, arg := range []string{"812", "3f9a12bc:0", "3f9a:812", "3F9A12BC:812", "3f9a12bc:", "3f9a12bc:-1", "3f9a12bc:8x"} {
		if _, _, err := parseID("tab", arg); err == nil || err.Error() != `tab id "`+arg+`" is not of the form <profile>:<number> that tab list prints` {
			t.Errorf("parseID(%q): err = %v", arg, err)
		}
	}
}

func TestListShowsEveryProfile(t *testing.T) {
	runtimeDir(t)
	startHost(t, "aaaa0001", "chrome", 1, []proto.Tab{{ID: 4, Window: 1, WindowType: "normal", Group: 7, Active: true, LastAccessed: 1761900000000.5, WindowFocusedAt: 1761900500000, Title: "PRs", URL: "https://github.com/pulls"}}, nil)
	startHost(t, "bbbb0002", "brave", 2, []proto.Tab{{ID: 4, Window: 3, Group: -1, Title: "News", URL: "https://orf.at"}}, nil)

	var out bytes.Buffer
	if err := tabList(&out, nil); err != nil {
		t.Fatal(err)
	}
	want := "aaaa0001:4\taaaa0001:1\taaaa0001:7\t*\tchrome\tnormal\t1761900000000\t1761900500000\tPRs\thttps://github.com/pulls\n" +
		"bbbb0002:4\tbbbb0002:3\t-\t-\tbrave\t-\t-\t-\tNews\thttps://orf.at\n"
	if out.String() != want {
		t.Fatalf("list =\n%s\nwant\n%s", out.String(), want)
	}

	out.Reset()
	if err := tabList(&out, []string{"--json"}); err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 2 {
		t.Fatalf("list --json = %s, %v", out.String(), err)
	}
	if r := rows[1]; r["id"] != "bbbb0002:4" || r["window"] != "bbbb0002:3" || r["group"] != "" || r["windowType"] != "" || r["lastAccessed"] != 0.0 || r["windowFocusedAt"] != 0.0 || r["browser"] != "brave" || r["profile"] != "bbbb0002" {
		t.Fatalf("row = %v", r)
	}
	if r := rows[0]; r["group"] != "aaaa0001:7" || r["windowType"] != "normal" || r["lastAccessed"] != 1761900000000.0 || r["windowFocusedAt"] != 1761900500000.0 {
		t.Fatalf("row = %v", r)
	}
}

func TestGroupsShowsEveryProfile(t *testing.T) {
	runtimeDir(t)
	startHostWithGroups(t, "aaaa0001", "chrome", 1, nil, []proto.Group{{ID: 7, Window: 1, Title: "chromectl"}}, nil)
	startHostWithGroups(t, "bbbb0002", "brave", 2, nil, []proto.Group{{ID: 8, Window: 3, Title: "revier"}}, nil)

	var out bytes.Buffer
	if err := groupList(&out, nil); err != nil {
		t.Fatal(err)
	}
	if want := "aaaa0001:7\taaaa0001:1\tchromectl\nbbbb0002:8\tbbbb0002:3\trevier\n"; out.String() != want {
		t.Fatalf("groups =\n%s\nwant\n%s", out.String(), want)
	}
}

// Of two profiles that hold a group of the title, the one that used it last
// raises it; the window id is only where a new group would go.
func TestActivateGroupGoesToTheProfileThatUsedTheGroupLast(t *testing.T) {
	runtimeDir(t)
	a, b := make(chan proto.Request, 1), make(chan proto.Request, 1)
	startHostWithGroups(t, "aaaa0001", "chrome", 1, nil, []proto.Group{{ID: 7, Window: 1, Title: "chromectl", LastAccessed: 100}}, a)
	startHostWithGroups(t, "bbbb0002", "brave", 2, nil, []proto.Group{{ID: 8, Window: 3, Title: "chromectl", LastAccessed: 200}, {ID: 9, Window: 3, Title: "chromectl2", LastAccessed: 300}}, b)

	var out bytes.Buffer
	if err := groupActivate(&out, []string{"chromectl", "https://example.com/chromectl", "aaaa0001:1"}); err != nil {
		t.Fatal(err)
	}
	if req := <-b; req.Cmd != "activate-group" || req.Title != "chromectl" || req.URL != "https://example.com/chromectl" || req.Window != 0 {
		t.Fatalf("profile bbbb0002 got %+v", req)
	}
	if len(a) != 0 {
		t.Fatalf("profile aaaa0001 got %+v", <-a)
	}
	if out.String() != "bbbb0002:900\tbbbb0002:1\tfalse\t\n" {
		t.Fatalf("group activate printed %q", out.String())
	}
}

// Without the group, the one profile that runs creates it. Titles compare
// exactly.
func TestActivateGroupCreatesInTheOnlyProfile(t *testing.T) {
	runtimeDir(t)
	got := make(chan proto.Request, 1)
	startHostWithGroups(t, "aaaa0001", "chrome", 1, nil, []proto.Group{{ID: 7, Window: 1, Title: "Chromectl"}}, got)

	if err := groupActivate(io.Discard, []string{"chromectl", "https://example.com/chromectl"}); err != nil {
		t.Fatal(err)
	}
	if req := <-got; req.Cmd != "activate-group" || req.Title != "chromectl" || req.Window != 0 {
		t.Fatalf("the extension got %+v", req)
	}
}

// Without the group and with several profiles, the window id names the
// profile that creates it; without one, it is bad usage.
func TestActivateGroupWithSeveralProfilesCreatesInTheWindowsProfile(t *testing.T) {
	runtimeDir(t)
	got := make(chan proto.Request, 1)
	startHost(t, "aaaa0001", "chrome", 1, []proto.Tab{{ID: 4, Window: 1}}, nil)
	startHost(t, "bbbb0002", "brave", 2, []proto.Tab{{ID: 5, Window: 3}}, got)

	err := groupActivate(io.Discard, []string{"chromectl", "https://example.com/chromectl"})
	if err == nil || !strings.HasPrefix(err.Error(), "several Chrome profiles run, so group activate needs a window id") || exitCode(err) != 2 {
		t.Fatalf("err = %v", err)
	}
	if err := groupActivate(io.Discard, []string{"chromectl", "https://example.com/chromectl", "bbbb0002:3"}); err != nil {
		t.Fatal(err)
	}
	if req := <-got; req.Window != 3 {
		t.Fatalf("the extension got %+v", req)
	}
}

func TestActivateGroupNeedsATitleAndAURL(t *testing.T) {
	runtimeDir(t)
	if err := groupActivate(io.Discard, []string{"", "https://example.com"}); exitCode(err) != 2 {
		t.Fatalf("empty title: err = %v", err)
	}
	if err := groupActivate(io.Discard, []string{"proj", ""}); exitCode(err) != 2 {
		t.Fatalf("empty url: err = %v", err)
	}
}

// fakeSocket serves a host socket for profile in sockets whose every
// connection gets reply, or is closed without one where reply is nil.
func fakeSocket(t *testing.T, sockets, profile string, browserPID int, reply *proto.Reply) {
	t.Helper()
	if err := os.MkdirAll(sockets, 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", filepath.Join(sockets, client.SocketName(profile, "brave", browserPID, starts.Add(1))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			var req proto.Request
			_ = json.NewDecoder(conn).Decode(&req)
			if reply != nil {
				_ = json.NewEncoder(conn).Encode(reply)
			}
			_ = conn.Close()
		}
	}()
}

// A profile that answers groups with an error holds no group activate-group
// could raise, so the group is created elsewhere; one that gives no reply may
// hold it, so none is.
func TestActivateGroupCreatesUnlessAProfileGaveNoReply(t *testing.T) {
	sockets := runtimeDir(t)
	got := make(chan proto.Request, 1)
	startHost(t, "aaaa0001", "chrome", 1, []proto.Tab{{ID: 4, Window: 1}}, got)
	fakeSocket(t, sockets, "bbbb0002", 2, &proto.Reply{Error: "unknown command groups"})

	if err := groupActivate(io.Discard, []string{"proj", "https://example.com/proj", "aaaa0001:1"}); err != nil {
		t.Fatal(err)
	}
	if req := <-got; req.Cmd != "activate-group" || req.Window != 1 {
		t.Fatalf("the extension got %+v", req)
	}

	fakeSocket(t, sockets, "cccc0003", 3, nil)
	err := groupActivate(io.Discard, []string{"proj", "https://example.com/proj", "aaaa0001:1"})
	if err == nil || err.Error() != "the group search is incomplete: a host above failed" || exitCode(err) != 4 {
		t.Fatalf("err = %v, code %d", err, exitCode(err))
	}
	if len(got) != 0 {
		t.Fatalf("the extension got %+v", <-got)
	}
}

// A host that closes the connection without a reply failed: list says so
// and exits 4, rather than leaving the profile out.
func TestListReportsAHostThatGaveNoReply(t *testing.T) {
	sockets := runtimeDir(t)
	startHost(t, "aaaa0001", "chrome", 1, []proto.Tab{{ID: 4, Window: 1}}, nil)
	fakeSocket(t, sockets, "bbbb0002", 2, nil)

	var out bytes.Buffer
	err := tabList(&out, nil)
	if err == nil || exitCode(err) != 4 {
		t.Fatalf("err = %v, code %d", err, exitCode(err))
	}
	if !strings.HasPrefix(out.String(), "aaaa0001:4\t") {
		t.Fatalf("list = %q", out.String())
	}
}

// Where no profile answers, open reports why, not that it needs a window.
func TestOpenWhereNoProfileAnswersSaysWhy(t *testing.T) {
	sockets := runtimeDir(t)
	fakeSocket(t, sockets, "aaaa0001", 1, nil)
	fakeSocket(t, sockets, "bbbb0002", 2, nil)

	if err := tabOpen(io.Discard, []string{"https://example.com"}); exitCode(err) != 4 {
		t.Fatalf("err = %v, code %d", err, exitCode(err))
	}
}

// Without a runtime directory no host can listen: that is no host, exit 5.
func TestNoSocketDirIsNoHost(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	if _, err := os.Stat(fmt.Sprintf("/run/user/%d", os.Getuid())); err == nil {
		t.Skip("this machine has /run/user/<uid>")
	}
	if err := tabList(io.Discard, nil); exitCode(err) != 5 {
		t.Fatalf("err = %v, code %d", err, exitCode(err))
	}
}

func TestTimeoutMustBeMoreThanZero(t *testing.T) {
	runtimeDir(t)
	if err := tabList(io.Discard, []string{"--timeout", "0s"}); exitCode(err) != 2 {
		t.Fatalf("err = %v", err)
	}
}

func TestExitCodes(t *testing.T) {
	runtimeDir(t)
	if err := tabList(io.Discard, nil); exitCode(err) != 5 {
		t.Fatalf("no host: err = %v, code %d", err, exitCode(err))
	}
	if err := tabCommand("activate", []string{"812"}); exitCode(err) != 2 {
		t.Fatalf("bad id: err = %v, code %d", err, exitCode(err))
	}
	if err := tabCommand("activate", []string{"cccc0003:1", "extra"}); exitCode(err) != 2 {
		t.Fatalf("extra argument: err = %v, code %d", err, exitCode(err))
	}
	startHost(t, "aaaa0001", "chrome", 1, nil, nil)
	if err := tabCommand("activate", []string{"cccc0003:4"}); exitCode(err) != 5 {
		t.Fatalf("no host for the profile: err = %v, code %d", err, exitCode(err))
	}
	if code := exitCode(errors.New("No tab with id: 99.")); code != 1 {
		t.Fatalf("Chrome's error: code %d", code)
	}
}

// An extension that predates a command answers it with the command's wire
// name, which the user never typed; the CLI says to install and reload it, and
// exits 5. The answer stays in the message, for a developer who misspelled the
// command.
func TestACommandTheExtensionDoesNotKnowSaysReloadIt(t *testing.T) {
	sockets := runtimeDir(t)
	fakeSocket(t, sockets, "aaaa0001", 1, &proto.Reply{Error: "unknown command add-to-group"})

	err := groupAdd(io.Discard, []string{"proj", "aaaa0001:5"})
	const want = "the chromectl extension is older than chromectl (it answered: unknown command add-to-group): run `chromectl install`, then reload it at chrome://extensions"
	if err == nil || err.Error() != want || exitCode(err) != 5 {
		t.Fatalf("err = %v, code %d", err, exitCode(err))
	}
}

func TestAStaleHostExits5(t *testing.T) {
	runtimeDir(t)
	startHost(t, "", "brave", 2, nil, nil)

	err := tabCommand("activate", []string{"cccc0003:4"})
	if err == nil || err.Error() != proto.StaleExtension || exitCode(err) != 5 {
		t.Fatalf("err = %v, code %d", err, exitCode(err))
	}
}

func TestActivateGoesToTheProfileItNames(t *testing.T) {
	runtimeDir(t)
	a, b := make(chan proto.Request, 1), make(chan proto.Request, 1)
	startHost(t, "aaaa0001", "chrome", 1, nil, a)
	startHost(t, "bbbb0002", "chrome", 1, nil, b)

	if err := tabCommand("activate", []string{"bbbb0002:4"}); err != nil {
		t.Fatal(err)
	}
	if req := <-b; req.Cmd != "activate" || req.Tab != 4 {
		t.Fatalf("profile bbbb0002 got %+v", req)
	}
	if len(a) != 0 {
		t.Fatalf("profile aaaa0001 got %+v", <-a)
	}
	if err := tabCommand("close", []string{"cccc0003:4"}); err == nil || !strings.Contains(err.Error(), "no chromectl host for profile cccc0003") {
		t.Fatalf("close in a profile that does not run: err = %v", err)
	}
}

func TestOpenWithOneProfileNeedsNoWindow(t *testing.T) {
	runtimeDir(t)
	got := make(chan proto.Request, 1)
	startHost(t, "aaaa0001", "chrome", 1, nil, got)

	var out bytes.Buffer
	if err := tabOpen(&out, []string{"https://example.com"}); err != nil {
		t.Fatal(err)
	}
	if req := <-got; req.URL != "https://example.com" || req.Window != 0 {
		t.Fatalf("the extension got %+v", req)
	}
	if out.String() != "aaaa0001:900\taaaa0001:1\n" {
		t.Fatalf("tab open printed %q", out.String())
	}
}

// No host can listen in a socket directory others can use, so it is no host.
func TestASocketDirOthersCanUseIsNoHost(t *testing.T) {
	sockets := runtimeDir(t)
	if err := os.Mkdir(sockets, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := tabList(io.Discard, nil); exitCode(err) != 5 {
		t.Fatalf("err = %v, exit %d", err, exitCode(err))
	}
}

// An empty url would open a New Tab page and hide the caller's bug.
func TestOpenNeedsAURL(t *testing.T) {
	runtimeDir(t)
	if err := tabOpen(io.Discard, []string{""}); exitCode(err) != 2 {
		t.Fatalf("err = %v", err)
	}
}

func TestOpenWithSeveralProfilesNeedsAWindow(t *testing.T) {
	runtimeDir(t)
	got := make(chan proto.Request, 1)
	// A popup or app window cannot take the new tab, so the hint skips it.
	startHost(t, "aaaa0001", "chrome", 1, []proto.Tab{{ID: 6, Window: 2, WindowType: "app"}, {ID: 4, Window: 1, WindowType: "normal"}}, nil)
	startHost(t, "bbbb0002", "brave", 2, []proto.Tab{{ID: 5, Window: 3, WindowType: "normal"}}, got)
	startHost(t, "cccc0003", "chrome", 1, nil, nil)
	startHost(t, "dddd0004", "chrome", 1, []proto.Tab{{ID: 7, Window: 4, WindowType: "popup"}}, nil)

	err := tabOpen(io.Discard, []string{"https://example.com"})
	want := "several Chrome profiles run, so tab open needs a window id, one of aaaa0001:1 (chrome), bbbb0002:3 (brave)" +
		"; without a normal window, and so out of reach of tab open: cccc0003 (chrome), dddd0004 (chrome)"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v", err)
	}
	var out bytes.Buffer
	if err := tabOpen(&out, []string{"--json", "https://example.com", "bbbb0002:3"}); err != nil {
		t.Fatal(err)
	}
	if req := <-got; req.Window != 3 {
		t.Fatalf("the extension got %+v", req)
	}
	if out.String() != `{"id":"bbbb0002:900","window":"bbbb0002:3"}`+"\n" {
		t.Fatalf("tab open --json printed %q", out.String())
	}
}

// A socket that refuses the connection is a dead host's: list skips it and
// removes it.
func TestListSkipsADeadHost(t *testing.T) {
	sockets := runtimeDir(t)
	startHost(t, "aaaa0001", "chrome", 1, []proto.Tab{{ID: 4, Window: 1}}, nil)
	dead := filepath.Join(sockets, client.SocketName("bbbb0002", "chrome", 1, 1))
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: dead, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false)
	_ = ln.Close()

	var out bytes.Buffer
	if err := tabList(&out, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "aaaa0001:4\t") || strings.Count(out.String(), "\n") != 1 {
		t.Fatalf("list = %q", out.String())
	}
	if _, err := os.Stat(dead); !os.IsNotExist(err) {
		t.Fatalf("the dead socket is still there: %v", err)
	}
}

// A host whose extension is older than the binary cannot list; list prints
// the others and says the list is incomplete.
func TestListWithAStaleHostIsIncomplete(t *testing.T) {
	runtimeDir(t)
	startHost(t, "aaaa0001", "chrome", 1, []proto.Tab{{ID: 4, Window: 1}}, nil)
	startHost(t, "", "brave", 2, nil, nil)

	var out bytes.Buffer
	err := tabList(&out, nil)
	if err == nil || !strings.HasPrefix(err.Error(), "the tab list is incomplete") {
		t.Fatalf("err = %v", err)
	}
	if !strings.HasPrefix(out.String(), "aaaa0001:4\t") {
		t.Fatalf("list = %q", out.String())
	}
	// The stale host cannot say its profile, so it may be the one asked for.
	if err := tabCommand("activate", []string{"cccc0003:4"}); err == nil || err.Error() != proto.StaleExtension {
		t.Fatalf("activate in a profile that has no current host: err = %v", err)
	}
}

func TestListWithoutAnyHostSaysSo(t *testing.T) {
	runtimeDir(t)
	if err := tabList(io.Discard, nil); err != client.ErrNoHost {
		t.Fatalf("err = %v, want ErrNoHost", err)
	}
}

// group add goes to the profile the tab id names, and no other.
func TestGroupAddGoesToTheTabsProfile(t *testing.T) {
	runtimeDir(t)
	a, b := make(chan proto.Request, 1), make(chan proto.Request, 1)
	startHost(t, "aaaa0001", "chrome", 1, nil, a)
	startHost(t, "bbbb0002", "brave", 2, nil, b)

	var out bytes.Buffer
	if err := groupAdd(&out, []string{"chromectl", "bbbb0002:4"}); err != nil {
		t.Fatal(err)
	}
	if req := <-b; req.Cmd != "add-to-group" || req.Tab != 4 || req.Title != "chromectl" {
		t.Fatalf("profile bbbb0002 got %+v", req)
	}
	if len(a) != 0 {
		t.Fatalf("profile aaaa0001 got %+v", <-a)
	}
	if out.String() != "bbbb0002:4\tbbbb0002:2\tbbbb0002:7\ttrue\n" {
		t.Fatalf("group add printed %q", out.String())
	}

	out.Reset()
	if err := groupAdd(&out, []string{"--json", "chromectl", "bbbb0002:4"}); err != nil {
		t.Fatal(err)
	}
	<-b
	if out.String() != `{"id":"bbbb0002:4","window":"bbbb0002:2","group":"bbbb0002:7","created":true}`+"\n" {
		t.Fatalf("group add --json printed %q", out.String())
	}
}

// An object needs an action it has; the error names the actions it has. A
// two-word argument is not a command and its action.
func TestAnObjectNeedsOneOfItsActions(t *testing.T) {
	for _, c := range []struct {
		run  func([]string) error
		args []string
		want string
	}{
		{tab, nil, "tab needs an action: list, activate, open, close"},
		{group, nil, "group needs an action: list, activate, add"},
		{group, []string{"groups"}, `unknown command "group groups"; the group actions are list, activate, add`},
		{tab, []string{"list x"}, `unknown command "tab list x"; the tab actions are list, activate, open, close`},
	} {
		if err := c.run(c.args); err == nil || err.Error() != c.want || exitCode(err) != 2 {
			t.Errorf("%q: err = %v", c.args, err)
		}
	}
}

func TestGroupAddNeedsATitleAndATabID(t *testing.T) {
	runtimeDir(t)
	for _, args := range [][]string{{"", "aaaa0001:4"}, {"chromectl", "4"}, {"chromectl"}, {"chromectl", "aaaa0001:4", "extra"}} {
		if err := groupAdd(io.Discard, args); exitCode(err) != 2 {
			t.Errorf("group add %q: err = %v", args, err)
		}
	}
}
