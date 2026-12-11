// chromectl controls Chrome tabs from the command line through a small
// extension. Chrome starts `chromectl host` for the extension; every other
// subcommand talks to that host over a Unix socket.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/hk9890/chromectl"
	"github.com/hk9890/chromectl/internal/build"
	"github.com/hk9890/chromectl/internal/client"
	"github.com/hk9890/chromectl/internal/hostd"
	"github.com/hk9890/chromectl/internal/proto"
)

const usage = `usage: chromectl <command> [args]

  tab list [--json]            every tab of every profile: id, window, group,
                               active, browser, windowType, lastAccessed,
                               windowFocusedAt, title, url (tab-separated, or
                               a JSON array)
  tab activate <tab-id>        activate the tab and focus its window
  tab open [--json] <url> [window]
                               open url in a new tab, in the given window or the
                               last focused one; prints its id and window
  tab close <tab-id>           close the tab

  group list [--json]          every open tab group: id, window, title
  group activate [--json] <title> <url> [window]
                               raise the tab group titled title: activate its tab
                               at url, else under url, else its last used tab.
                               Without such a group, open url in a new group with
                               that title, in the given window or the last
                               focused one. Prints the tab's id, its window,
                               whether the group was created, and the tab's title
  group add [--json] <title> <tab-id>
                               put the tab in the tab group titled title, or in a
                               new group with that title in the tab's window.
                               Prints the tab's id, its window, the group's id,
                               and whether the group was created

  install                      copy this binary and the extension to ~/.local/share/chromectl
                               and register that copy as the native messaging host
  version                      print the version
  host                         the native messaging host; Chrome starts this, not you

Tab, window and group ids are <profile>:<number>, as tab list prints them.
With several profiles, tab open, and group activate where it creates a group,
need a window id.

Every command that calls Chrome takes --timeout <duration> (default 5s) before
its arguments. Exit codes: 1 an error from Chrome or chromectl, 2 bad usage,
4 no reply (the command may or may not have taken effect), 5 no host, or an
extension older than chromectl (install, then reload it).
`

func main() {
	var cmd string
	var args []string
	if len(os.Args) > 1 {
		cmd, args = os.Args[1], os.Args[2:]
	}
	// Chrome starts the native host as `chromectl <origin> --parent-window=0`;
	// the manifest names a binary and cannot add a `host` argument.
	if strings.HasPrefix(cmd, "chrome-extension://") {
		cmd = "host"
	}
	var err error
	switch cmd {
	case "tab":
		err = tab(args)
	case "group":
		err = group(args)
	case "install":
		err = install(os.Stdout, args)
	case "host":
		if err := host(); err != nil {
			log.Print(err)
			os.Exit(exitCode(err))
		}
	case "version", "--version":
		fmt.Println("chromectl", build.Line())
	case "-h", "--help", "help":
		fmt.Print(usage)
	case "":
		err = badUsage("needs a command\n%s", strings.TrimSuffix(usage, "\n"))
	default:
		err = badUsage("unknown command %q\n%s", cmd, strings.TrimSuffix(usage, "\n"))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "chromectl:", err)
		os.Exit(exitCode(err))
	}
}

// actions are the actions of each object, in the order usage lists them.
var actions = map[string]string{
	"tab":   "list, activate, open, close",
	"group": "list, activate, add",
}

// action splits args into the action on object and its arguments. With no
// action, or help in its place, it returns the error main reports.
func action(object string, args []string) (string, []string, error) {
	if len(args) == 0 {
		return "", nil, badUsage("%s needs an action: %s", object, actions[object])
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Print(usage)
		return "", nil, nil
	}
	return args[0], args[1:], nil
}

func unknownAction(object, act string) error {
	return badUsage("unknown command \"%s %s\"; the %s actions are %s", object, act, object, actions[object])
}

func tab(args []string) error {
	act, args, err := action("tab", args)
	switch {
	case err != nil || act == "":
		return err
	case act == "list":
		return tabList(os.Stdout, args)
	case act == "activate", act == "close":
		return tabCommand(act, args)
	case act == "open":
		return tabOpen(os.Stdout, args)
	}
	return unknownAction("tab", act)
}

func group(args []string) error {
	act, args, err := action("group", args)
	switch {
	case err != nil || act == "":
		return err
	case act == "list":
		return groupList(os.Stdout, args)
	case act == "activate":
		return groupActivate(os.Stdout, args)
	case act == "add":
		return groupAdd(os.Stdout, args)
	}
	return unknownAction("group", act)
}

// host runs the native messaging host for the browser that started it, its
// parent. Where it cannot start, it logs why and waits for Chrome to close the
// pipe, because exiting would only make the extension start it again every
// two seconds.
func host() error {
	log.SetPrefix("chromectl host: ")
	// Without this, a write to Chrome's closed stdout kills the process
	// before Run can tell its callers that Chrome went away.
	signal.Ignore(syscall.SIGPIPE)
	dir, err := client.SocketDir()
	var start int64
	if err == nil {
		start, err = hostd.StartTime()
	}
	if err != nil {
		log.Printf("no call can reach this host until Chrome closes the pipe: %v", err)
		_, err = io.Copy(io.Discard, os.Stdin)
		return err
	}
	browser := os.Getppid()
	return hostd.Run(os.Stdin, os.Stdout, dir, hostd.Self{Browser: hostd.Browser(browser), BrowserPID: browser, Start: start})
}

// install copies this binary and the extension to one directory whose path
// no upgrade changes, then writes the native messaging manifest into every
// Chrome-family config directory that exists, pointing at that copy.
func install(w io.Writer, args []string) error {
	if len(args) != 0 {
		return badUsage("install takes no arguments")
	}
	data, err := xdgDir("XDG_DATA_HOME", ".local/share")
	if err != nil {
		return err
	}
	cfg, err := xdgDir("XDG_CONFIG_HOME", ".config")
	if err != nil {
		return err
	}
	var browserDirs []string
	for _, browser := range []string{"google-chrome", "google-chrome-beta", "google-chrome-unstable", "chromium", "BraveSoftware/Brave-Browser"} {
		dir := filepath.Join(cfg, browser)
		if _, err := os.Stat(dir); err == nil {
			browserDirs = append(browserDirs, dir)
		}
	}
	if len(browserDirs) == 0 {
		return fmt.Errorf("no Chrome-family config directory found under %s", cfg)
	}

	dir := filepath.Join(data, "chromectl")
	host := filepath.Join(dir, "chromectl")
	if err := copySelf(host); err != nil {
		return err
	}
	extDir := filepath.Join(dir, "extension")
	if err := writeExtension(extDir); err != nil {
		return err
	}

	manifest, _ := json.MarshalIndent(map[string]any{
		"name":            proto.HostName,
		"description":     "chromectl native messaging host",
		"path":            host,
		"type":            "stdio",
		"allowed_origins": []string{"chrome-extension://" + proto.ExtensionID + "/"},
	}, "", "  ")
	// A browser whose manifest does not name this host has never been offered
	// the extension at extDir: it needs the first install, the others a reload.
	var written, upgrade, first []string
	for _, browserDir := range browserDirs {
		path := filepath.Join(browserDir, "NativeMessagingHosts", proto.HostName+".json")
		browser, _ := filepath.Rel(cfg, browserDir)
		if manifestNames(path, host) {
			upgrade = append(upgrade, browser)
		} else {
			first = append(first, browser)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, manifest, 0o644); err != nil {
			return err
		}
		written = append(written, path)
	}
	if _, err := fmt.Fprintf(w, "installed %s and %s\nwrote:\n  %s\n\n", host, extDir, strings.Join(written, "\n  ")); err != nil {
		return err
	}
	if len(upgrade) > 0 {
		if _, err := fmt.Fprintf(w, "upgrade: in %s, click reload on the chromectl card at chrome://extensions\n", strings.Join(upgrade, ", ")); err != nil {
			return err
		}
	}
	if len(first) > 0 {
		_, err = fmt.Fprintf(w, "first install: in %s, load %s as an unpacked extension at chrome://extensions (id %s)\n", strings.Join(first, ", "), extDir, proto.ExtensionID)
	}
	return err
}

// manifestNames reports whether the native messaging manifest at path names
// host as its binary.
func manifestNames(path, host string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var m struct {
		Path string `json:"path"`
	}
	return json.Unmarshal(raw, &m) == nil && m.Path == host
}

// xdgDir reads an XDG base directory variable, or returns fallback under the
// home directory. The spec makes a relative value invalid, and Chrome refuses
// a relative host path in the manifest.
func xdgDir(name, fallback string) (string, error) {
	if dir := os.Getenv(name); filepath.IsAbs(dir) {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, fallback), nil
}

// copySelf puts a copy of the running binary at dst. It renames a temporary
// file over dst, because a host Chrome runs from dst cannot be written in place.
func copySelf(dst string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	src, err := os.Open(exe)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".chromectl-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := io.Copy(tmp, src); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dst)
}

// writeExtension replaces dir with the embedded extension, so no file a
// previous version had is left behind. It writes a sibling directory first
// and renames it into place, because Chrome loads the extension from dir and
// must not find it half written. Between the two renames dir is absent for
// an instant; where the second rename fails, the old copy goes back.
func writeExtension(dir string) error {
	ext, err := fs.Sub(chromectl.Extension, "extension")
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dir), ".extension-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if err := os.CopyFS(tmp, ext); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	old := tmp + ".old"
	if err := os.Rename(dir, old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(tmp, dir); err != nil {
		_ = os.Rename(old, dir)
		return err
	}
	// The new copy is in place; a leftover old copy is not worth failing
	// install before it writes the manifests.
	_ = os.RemoveAll(old)
	return nil
}
