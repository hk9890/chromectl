// Package proto is the one message shape both sides of chromectl speak: the
// CLI to the host over the socket, and the host to the extension over native
// messaging. The host assigns Seq; the extension echoes it.
package proto

import "encoding/json"

// Request names a command and carries its arguments flat, as the extension
// reads them. Only the fields a command uses are set. The id is always sent:
// Chrome reads a missing tab id as the current tab, and a 0 as no tab.
type Request struct {
	Seq    uint64 `json:"seq,omitempty"`
	Cmd    string `json:"cmd"`
	Tab    int    `json:"id"`
	URL    string `json:"url,omitempty"`
	Window int    `json:"window,omitempty"`
	// Title is a tab group's title, compared exactly.
	Title string `json:"title,omitempty"`
}

// The commands the extension implements, as Request.Cmd carries them. Every
// Cmd constant must be a key of commands in extension/background.js;
// embed_test.go checks it.
const (
	CmdIdentify      = "identify"
	CmdList          = "list"
	CmdActivate      = "activate"
	CmdOpen          = "open"
	CmdClose         = "close"
	CmdGroups        = "groups"
	CmdActivateGroup = "activate-group"
	CmdAddToGroup    = "add-to-group"
)

// Reply carries the command's result, or the reason it failed.
type Reply struct {
	Seq    uint64          `json:"seq"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// Tab is one entry of a list result.
type Tab struct {
	ID     int `json:"id"`
	Window int `json:"window"`
	// Group is Chrome's group id, -1 for a tab in no group. An extension
	// older than groups sends none, which decodes as 0, also no group.
	Group  int  `json:"group"`
	Active bool `json:"active"`
	// WindowType is Chrome's type of the tab's window: normal, popup, app.
	// An extension older than the field sends none.
	WindowType string `json:"windowType"`
	// LastAccessed is when the tab last became active in its window, in
	// milliseconds since the epoch, so tabs of different browsers compare.
	// An extension older than the field, or a Chrome older than 121, sends
	// none, which decodes as 0.
	LastAccessed float64 `json:"lastAccessed"`
	// WindowFocusedAt is when the tab's window last got the focus, in
	// milliseconds since the epoch. The extension learns it from focus
	// events, so it is 0 for a window that has not had the focus since the
	// extension started, and from an extension older than the field.
	WindowFocusedAt float64 `json:"windowFocusedAt"`
	Title           string  `json:"title"`
	URL             string  `json:"url"`
}

// Group is one entry of a groups result. LastAccessed is the latest of its
// tabs', in milliseconds since the epoch, so groups of different browsers
// compare.
type Group struct {
	ID           int     `json:"id"`
	Window       int     `json:"window"`
	Title        string  `json:"title"`
	LastAccessed float64 `json:"lastAccessed"`
}

// Raised is the result of activate-group: the tab it activated, whether it
// created the group, and the tab's title.
type Raised struct {
	ID      int    `json:"id"`
	Window  int    `json:"window"`
	Created bool   `json:"created"`
	Title   string `json:"title"`
}

// Grouped is the result of add-to-group: the tab, the window it is in after
// the move, its group, and whether the call created the group.
type Grouped struct {
	ID      int  `json:"id"`
	Window  int  `json:"window"`
	Group   int  `json:"group"`
	Created bool `json:"created"`
}

// Identity is the result of the identify request the host sends the
// extension when it starts: the profile's id, ProfileID.
type Identity struct {
	Profile string `json:"profile"`
}

// ProfileID is the form of a profile id, as a regular expression: 8 hex
// digits, which the extension makes and the host, the socket name and every
// tab id carry.
const ProfileID = `[0-9a-f]{8}`

// StaleExtension is the answer of a host whose extension is older than its
// binary and does not know identify. Hosts of every earlier version send this
// text and the CLI matches it byte for byte, so it never changes.
const StaleExtension = "the chromectl extension is older than chromectl: reload it at chrome://extensions"

// ExtensionID is fixed by the "key" field in extension/manifest.json.
const ExtensionID = "mpnpeobidlmllklmdpnkhhhblkbhpmcp"

// HostName is the native messaging host the extension connects to.
const HostName = "com.hk9890.chromectl"
