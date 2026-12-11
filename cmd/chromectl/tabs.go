package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hk9890/chromectl/internal/client"
	"github.com/hk9890/chromectl/internal/proto"
)

// newFlagSet exits 2 on a bad flag, as main does for an unknown command, and
// 0 on -h. Both print the usage once, to stderr.
func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	fs.Usage = func() { _, _ = fmt.Fprint(fs.Output(), usage) }
	return fs
}

// flags are the flags of a command that calls a host: --timeout, and --json
// where the command prints a result.
type flags struct {
	*flag.FlagSet
	json    *bool
	timeout *time.Duration
}

func newFlags(name string, withJSON bool) flags {
	f := flags{FlagSet: newFlagSet(name), json: new(bool)}
	if withJSON {
		f.json = f.Bool("json", false, "print JSON")
	}
	f.timeout = f.Duration("timeout", client.Timeout, "how long each call to a host waits")
	return f
}

// parse reads args and sets how long each call waits.
func (f flags) parse(args []string) error {
	_ = f.Parse(args)
	if *f.timeout <= 0 {
		return badUsage("--timeout must be more than zero, not %s", *f.timeout)
	}
	client.Timeout = *f.timeout
	return nil
}

// usageError is a call chromectl cannot make sense of. It exits 2.
type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

func badUsage(format string, args ...any) error {
	return usageError{fmt.Sprintf(format, args...)}
}

// noHostError is client.ErrNoHost with its own reason: a profile no host
// serves, or a socket directory no host could listen in. Nothing reached
// Chrome.
type noHostError struct{ msg string }

func (e noHostError) Error() string { return e.msg }

func (e noHostError) Is(target error) bool { return target == client.ErrNoHost }

func noHostFor(profile string) error {
	return noHostError{fmt.Sprintf("no chromectl host for profile %s: is that profile still open?", profile)}
}

// incompleteError is a fan-out that printed what answered while a host did
// not. It exits as its first failure does.
type incompleteError struct {
	what  string
	first error
}

func (e incompleteError) Error() string {
	return "the " + e.what + " is incomplete: a host above failed"
}

func (e incompleteError) Unwrap() error { return e.first }

// exitCode maps an error to the code the caller branches on. 4 and 5 mean
// what they mean in wctl, timed out and not available, so a caller that runs
// both tools reads them the same way; 1 and 2 do not.
func exitCode(err error) int {
	var bad usageError
	var noReply *client.NoReplyError
	switch {
	case errors.As(err, &bad):
		return 2
	case errors.As(err, &noReply):
		return 4
	case errors.Is(err, client.ErrNoHost), errors.As(err, new(client.StaleError)):
		return 5
	}
	return 1
}

var compositeID = regexp.MustCompile(`^(` + proto.ProfileID + `):([0-9]+)$`)

// parseID reads a tab or window id as tab list prints it: the profile that owns
// it, a colon, and Chrome's number, which starts at 1.
func parseID(kind, arg string) (profile string, id int, err error) {
	m := compositeID.FindStringSubmatch(arg)
	if m != nil {
		id, err = strconv.Atoi(m[2])
	}
	if m == nil || err != nil || id < 1 {
		return "", 0, badUsage("%s id %q is not of the form <profile>:<number> that tab list prints", kind, arg)
	}
	return m[1], id, nil
}

func composite(profile string, id int) string { return fmt.Sprintf("%s:%d", profile, id) }

func hosts() ([]client.Host, error) {
	dir, err := client.SocketDir()
	if err != nil {
		return nil, noHostError{err.Error()}
	}
	hs, err := client.Hosts(dir)
	if err != nil {
		return nil, noHostError{err.Error()}
	}
	return hs, nil
}

// hostFor returns the host of profile, or the error that says why there is
// none.
func hostFor(hs []client.Host, profile string) (client.Host, error) {
	for _, h := range hs {
		if h.Profile == profile && h.Conflict != "" {
			return h, errors.New(h.Conflict)
		}
		if h.Profile == profile {
			return h, nil
		}
	}
	if len(hs) == 0 {
		return client.Host{}, client.ErrNoHost
	}
	if err := staleReason(hs); err != nil {
		return client.Host{}, err
	}
	return client.Host{}, noHostFor(profile)
}

// staleReason returns the answer of a stale host, which cannot serve and
// cannot say which profile it is, so it may be the one the caller wants.
func staleReason(hs []client.Host) error {
	for _, h := range hs {
		if h.Profile != "" {
			continue
		}
		if err := client.Call(h.Path, proto.Request{Cmd: proto.CmdList}, nil); err != nil && !errors.Is(err, client.ErrNoHost) {
			return err
		}
	}
	return nil
}

// callProfile sends req to the host of profile among hs.
func callProfile(hs []client.Host, profile string, req proto.Request, out any) error {
	h, err := hostFor(hs, profile)
	if err != nil {
		return err
	}
	if err := client.Call(h.Path, req, out); !errors.Is(err, client.ErrNoHost) {
		return err
	}
	return noHostFor(profile)
}

// tabCommand runs the action act, activate or close, on the one tab args name.
func tabCommand(act string, args []string) error {
	f := newFlags("tab "+act, false)
	if err := f.parse(args); err != nil {
		return err
	}
	if f.NArg() != 1 {
		return badUsage("tab %s takes exactly one tab id", act)
	}
	var req proto.Request
	switch act {
	case "activate":
		req.Cmd = proto.CmdActivate
	case "close":
		req.Cmd = proto.CmdClose
	default:
		return unknownAction("tab", act)
	}
	_, err := callTab(f.Arg(0), req, nil)
	return err
}

// callTab sends req for the tab id arg names to the host of its profile, and
// returns that profile.
func callTab(arg string, req proto.Request, out any) (profile string, err error) {
	if profile, req.Tab, err = parseID("tab", arg); err != nil {
		return "", err
	}
	hs, err := hosts()
	if err != nil {
		return "", err
	}
	return profile, callProfile(hs, profile, req, out)
}

// hostAnswer is one host's result to a request every host was asked.
type hostAnswer[T any] struct {
	host   client.Host
	result T
}

// askAll sends req to every host at once. A dead host is left out; every
// other failure is written to stderr and returned, in the order of hs.
func askAll[T any](hs []client.Host, req proto.Request) (answers []hostAnswer[T], failures []error) {
	results := make([]T, len(hs))
	errs := make([]error, len(hs))
	var wg sync.WaitGroup
	for i, h := range hs {
		if h.Conflict != "" {
			errs[i] = errors.New(h.Conflict)
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = client.Call(h.Path, req, &results[i])
		}()
	}
	wg.Wait()
	for i, h := range hs {
		switch err := errs[i]; {
		case err == nil:
			answers = append(answers, hostAnswer[T]{h, results[i]})
		case errors.Is(err, client.ErrNoHost):
		default:
			failures = append(failures, err)
			fmt.Fprintf(os.Stderr, "chromectl: %s %s: %v\n", h.Browser, profileLabel(h), err)
		}
	}
	return answers, failures
}

func profileLabel(h client.Host) string {
	if h.Profile == "" {
		return "(old extension)"
	}
	return h.Profile
}

func tabList(w io.Writer, args []string) error {
	f := newFlags("tab list", true)
	if err := f.parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return badUsage("tab list takes no arguments")
	}
	hs, err := hosts()
	if err != nil {
		return err
	}
	answers, failures := askAll[[]proto.Tab](hs, proto.Request{Cmd: proto.CmdList})
	if len(answers) == 0 && len(failures) == 0 {
		return client.ErrNoHost
	}

	type row struct {
		ID              string `json:"id"`
		Window          string `json:"window"`
		Group           string `json:"group"`
		Active          bool   `json:"active"`
		Browser         string `json:"browser"`
		Profile         string `json:"profile"`
		WindowType      string `json:"windowType"`
		LastAccessed    int64  `json:"lastAccessed"`
		WindowFocusedAt int64  `json:"windowFocusedAt"`
		Title           string `json:"title"`
		URL             string `json:"url"`
	}
	rows := []row{}
	for _, a := range answers {
		for _, t := range a.result {
			r := row{
				ID:              composite(a.host.Profile, t.ID),
				Window:          composite(a.host.Profile, t.Window),
				WindowType:      t.WindowType,
				Active:          t.Active,
				LastAccessed:    int64(t.LastAccessed),
				WindowFocusedAt: int64(t.WindowFocusedAt),
				Browser:         a.host.Browser,
				Profile:         a.host.Profile,
				Title:           t.Title,
				URL:             t.URL,
			}
			if t.Group > 0 {
				r.Group = composite(a.host.Profile, t.Group)
			}
			rows = append(rows, r)
		}
	}
	if *f.json {
		err = printJSON(w, rows)
	} else {
		for _, r := range rows {
			active := "-"
			if r.Active {
				active = "*"
			}
			if _, err = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.ID, r.Window, orDash(r.Group), active, r.Browser, orDash(r.WindowType), millisOrDash(r.LastAccessed), millisOrDash(r.WindowFocusedAt), r.Title, r.URL); err != nil {
				break
			}
		}
	}
	if err == nil && len(failures) > 0 {
		err = incompleteError{"tab list", failures[0]}
	}
	return err
}

// millisOrDash is ms in decimal, or "-" for a time the extension does not
// know, which it sends as 0.
func millisOrDash(ms int64) string {
	if ms <= 0 {
		return "-"
	}
	return strconv.FormatInt(ms, 10)
}

// orDash is s, or "-" for an empty s, so a tab-separated column is never empty.
func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func groupList(w io.Writer, args []string) error {
	f := newFlags("group list", true)
	if err := f.parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return badUsage("group list takes no arguments")
	}
	hs, err := hosts()
	if err != nil {
		return err
	}
	answers, failures := askAll[[]proto.Group](hs, proto.Request{Cmd: proto.CmdGroups})
	if len(answers) == 0 && len(failures) == 0 {
		return client.ErrNoHost
	}

	type row struct {
		ID     string `json:"id"`
		Window string `json:"window"`
		Title  string `json:"title"`
	}
	rows := []row{}
	for _, a := range answers {
		for _, g := range a.result {
			rows = append(rows, row{composite(a.host.Profile, g.ID), composite(a.host.Profile, g.Window), g.Title})
		}
	}
	if *f.json {
		err = printJSON(w, rows)
	} else {
		for _, r := range rows {
			if _, err = fmt.Fprintf(w, "%s\t%s\t%s\n", r.ID, r.Window, r.Title); err != nil {
				break
			}
		}
	}
	if err == nil && len(failures) > 0 {
		err = incompleteError{"group list", failures[0]}
	}
	return err
}

// groupActivate raises the group titled title in the profile that used it
// last, or creates it with url: in the window's profile where a window id is
// given, else in the one profile that runs.
func groupActivate(w io.Writer, args []string) error {
	f := newFlags("group activate", true)
	if err := f.parse(args); err != nil {
		return err
	}
	if f.NArg() < 2 || f.NArg() > 3 {
		return badUsage("group activate takes a title, a url and an optional window id")
	}
	req := proto.Request{Cmd: proto.CmdActivateGroup, Title: f.Arg(0), URL: f.Arg(1)}
	if req.Title == "" || req.URL == "" {
		return badUsage("group activate needs a title and a url that are not empty")
	}
	var windowProfile string
	if f.NArg() == 3 {
		p, window, err := parseID("window", f.Arg(2))
		if err != nil {
			return err
		}
		windowProfile, req.Window = p, window
	}
	hs, err := hosts()
	if err != nil {
		return err
	}

	answers, failures := askAll[[]proto.Group](hs, proto.Request{Cmd: proto.CmdGroups})
	profile, latest := "", -1.0
	for _, a := range answers {
		for _, g := range a.result {
			if g.Title == req.Title && g.LastAccessed > latest {
				profile, latest = a.host.Profile, g.LastAccessed
			}
		}
	}
	switch {
	case profile != "" && profile != windowProfile:
		// The group is found; the window is only where a new one would go.
		req.Window = 0
	case profile != "":
	case silent(failures) != nil:
		// The host that gave no reply may hold the group, so none is
		// created. A host that answered with an error holds none it can raise.
		return incompleteError{"group search", silent(failures)}
	case windowProfile != "":
		profile = windowProfile
	default:
		if profile, err = onlyProfile(hs, "group activate"); err != nil {
			return err
		}
	}

	var raised proto.Raised
	if err := callProfile(hs, profile, req, &raised); err != nil {
		return err
	}
	id, window := composite(profile, raised.ID), composite(profile, raised.Window)
	if *f.json {
		return printJSON(w, struct {
			ID      string `json:"id"`
			Window  string `json:"window"`
			Created bool   `json:"created"`
			Title   string `json:"title"`
		}{id, window, raised.Created, raised.Title})
	}
	_, err = fmt.Fprintf(w, "%s\t%s\t%t\t%s\n", id, window, raised.Created, raised.Title)
	return err
}

// silent returns the first failure that is no reply at all, or nil.
func silent(failures []error) error {
	for _, err := range failures {
		var noReply *client.NoReplyError
		if errors.As(err, &noReply) {
			return err
		}
	}
	return nil
}

func tabOpen(w io.Writer, args []string) error {
	f := newFlags("tab open", true)
	if err := f.parse(args); err != nil {
		return err
	}
	if f.NArg() < 1 || f.NArg() > 2 {
		return badUsage("tab open takes a url and an optional window id")
	}
	if f.Arg(0) == "" {
		return badUsage("tab open needs a url that is not empty")
	}
	req := proto.Request{Cmd: proto.CmdOpen, URL: f.Arg(0)}
	var profile string
	if f.NArg() == 2 {
		p, window, err := parseID("window", f.Arg(1))
		if err != nil {
			return err
		}
		profile, req.Window = p, window
	}
	hs, err := hosts()
	if err != nil {
		return err
	}
	if profile == "" {
		if profile, err = onlyProfile(hs, "tab open"); err != nil {
			return err
		}
	}
	var opened proto.Tab
	if err := callProfile(hs, profile, req, &opened); err != nil {
		return err
	}
	id, window := composite(profile, opened.ID), composite(profile, opened.Window)
	if *f.json {
		return printJSON(w, struct {
			ID     string `json:"id"`
			Window string `json:"window"`
		}{id, window})
	}
	_, err = fmt.Fprintf(w, "%s\t%s\n", id, window)
	return err
}

// groupAdd puts the tab in the group titled title in the tab's profile, or in
// a new group with that title in the tab's window. A group in another profile
// cannot take the tab, so no other host is asked.
func groupAdd(w io.Writer, args []string) error {
	f := newFlags("group add", true)
	if err := f.parse(args); err != nil {
		return err
	}
	if f.NArg() != 2 {
		return badUsage("group add takes a title and a tab id")
	}
	if f.Arg(0) == "" {
		return badUsage("group add needs a title that is not empty")
	}
	var grouped proto.Grouped
	profile, err := callTab(f.Arg(1), proto.Request{Cmd: proto.CmdAddToGroup, Title: f.Arg(0)}, &grouped)
	if err != nil {
		return err
	}
	tab, window, group := composite(profile, grouped.ID), composite(profile, grouped.Window), composite(profile, grouped.Group)
	if *f.json {
		return printJSON(w, struct {
			ID      string `json:"id"`
			Window  string `json:"window"`
			Group   string `json:"group"`
			Created bool   `json:"created"`
		}{tab, window, group, grouped.Created})
	}
	_, err = fmt.Fprintf(w, "%s\t%s\t%s\t%t\n", tab, window, group, grouped.Created)
	return err
}

// onlyProfile returns the profile cmd uses without a window id: the one that
// runs. With several, it is bad usage, and the error lists a normal window id
// of each, so the caller can choose: a popup or an app window cannot take a
// new tab or group. It asks each for its tabs to learn a window id; that costs
// a round trip only on the way to an error.
func onlyProfile(hs []client.Host, cmd string) (string, error) {
	var live []client.Host
	for _, h := range hs {
		if h.Profile != "" && h.Conflict == "" {
			live = append(live, h)
		}
	}
	if len(live) == 1 {
		return live[0].Profile, nil
	}
	if len(live) == 0 {
		for _, h := range hs {
			if h.Conflict != "" {
				return "", errors.New(h.Conflict)
			}
		}
		if err := staleReason(hs); err != nil {
			return "", err
		}
		return "", client.ErrNoHost
	}
	answers, failures := askAll[[]proto.Tab](live, proto.Request{Cmd: proto.CmdList})
	if len(answers) == 1 && len(failures) == 0 {
		return answers[0].host.Profile, nil
	}
	if len(answers) == 0 && len(failures) > 0 {
		return "", failures[0]
	}
	if len(answers) == 0 {
		return "", client.ErrNoHost
	}
	var windows, windowless []string
	for _, a := range answers {
		// An extension older than windowType sends none.
		i := slices.IndexFunc(a.result, func(t proto.Tab) bool { return t.WindowType == "normal" || t.WindowType == "" })
		if i >= 0 {
			windows = append(windows, fmt.Sprintf("%s (%s)", composite(a.host.Profile, a.result[i].Window), a.host.Browser))
		} else {
			windowless = append(windowless, fmt.Sprintf("%s (%s)", a.host.Profile, a.host.Browser))
		}
	}
	msg := "several Chrome profiles run, so " + cmd + " needs a window id"
	if len(windows) > 0 {
		msg += ", one of " + strings.Join(windows, ", ")
	}
	if len(windowless) > 0 {
		msg += "; without a normal window, and so out of reach of " + cmd + ": " + strings.Join(windowless, ", ")
	}
	return "", badUsage("%s", msg)
}

// printJSON writes v as one line of JSON. URLs keep their & < > as is.
func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}
