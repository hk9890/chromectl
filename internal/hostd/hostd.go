// Package hostd is the process Chrome starts for the extension. It relays
// requests from a Unix socket to the extension over stdin/stdout and returns
// each reply to the connection that asked. It lives as long as Chrome keeps
// the pipe open.
package hostd

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hk9890/chromectl/internal/client"
	"github.com/hk9890/chromectl/internal/native"
	"github.com/hk9890/chromectl/internal/proto"
)

// lastReplyWindow is how long a caller has to read its reply once Chrome is
// gone, so a caller that never reads cannot keep the host alive.
const lastReplyWindow = time.Second

// backlogWindow is how long the host keeps accepting once Chrome is gone and
// its socket name is removed: long enough to take each caller that connected
// before, so that caller is told, and not reset.
const backlogWindow = 50 * time.Millisecond

// listenRetry is how often a host that cannot listen tries again, so it
// serves once the user fixes the cause, without a reload. A test shortens it.
var listenRetry = 5 * time.Second

var profileID = regexp.MustCompile(`^` + proto.ProfileID + `$`)

// Self is who a host is besides its profile: the browser that started it,
// and when the host started, StartTime. The socket name carries all three.
type Self struct {
	Browser    string
	BrowserPID int
	Start      int64
}

// Run serves Chrome's pipe until fromChrome reaches EOF. It first asks the
// extension for its profile id, then listens in dir at the name that tells
// the CLI who it is, client.SocketName. Where the extension cannot give the
// id, the host listens as a stale host and answers every call with the
// reason, because exiting would only make the extension start it again, and
// the reason would reach only Chrome's stderr. Where it cannot listen, it
// logs why and tries again every listenRetry, for the same reason. Run
// removes its socket when Chrome closes the pipe, and returns once every call
// it accepted has written its reply, so the process does not exit under it.
func Run(fromChrome io.Reader, toChrome io.Writer, dir string, self Self) error {
	h := &host{toChrome: toChrome, pending: map[uint64]chan answer{}, left: map[uint64]struct{}{}, inFlight: map[net.Conn]struct{}{}}

	readErr := make(chan error, 1)
	readDone := make(chan struct{})
	go func() {
		readErr <- h.readReplies(fromChrome)
		close(readDone)
	}()

	var id proto.Identity
	a := h.ask(nil, proto.Request{Cmd: proto.CmdIdentify})
	if a.gone != nil {
		return chromeEnded(<-readErr)
	}
	reply := a.reply
	if reply.Error == "" {
		_ = json.Unmarshal(reply.Result, &id)
	}
	switch {
	case strings.HasPrefix(reply.Error, "unknown command"):
		h.stale = proto.StaleExtension
	case reply.Error != "":
		h.stale = "the chromectl extension could not give its profile id: " + reply.Error
	case !profileID.MatchString(id.Profile):
		h.stale = fmt.Sprintf("the chromectl extension gave the profile id %q, not 8 hex digits", id.Profile)
	}
	if h.stale != "" {
		log.Print(h.stale)
		id.Profile = client.StaleProfile(os.Getpid())
	}

	name := client.SocketName(id.Profile, self.Browser, self.BrowserPID, self.Start)
	path, ln, err := listen(dir, name)
	if err != nil {
		for logged := ""; err != nil; path, ln, err = listen(dir, name) {
			if err.Error() != logged {
				logged = err.Error()
				log.Printf("cannot listen, and tries again every %s: %v", listenRetry, err)
			}
			select {
			case <-readDone:
				return chromeEnded(<-readErr)
			case <-time.After(listenRetry):
			}
		}
		log.Printf("listening at %s", path)
	}
	mine, _ := os.Stat(path)
	go func() {
		<-readDone
		// A host of a copied profile that started in the same clock tick may
		// have renamed its own socket over this one.
		if now, err := os.Stat(path); err == nil && os.SameFile(mine, now) {
			_ = os.Remove(path)
		}
		_ = ln.SetDeadline(time.Now().Add(backlogWindow))
	}()

	for {
		conn, err := ln.Accept()
		if errors.Is(err, os.ErrDeadlineExceeded) {
			break
		}
		if err != nil {
			log.Printf("accept: %v", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		h.mu.Lock()
		h.inFlight[conn] = struct{}{}
		h.inFlightDone.Add(1)
		h.mu.Unlock()
		go h.serve(conn)
	}
	_ = ln.Close()
	h.limitLastReplies()
	h.inFlightDone.Wait()
	return chromeEnded(<-readErr)
}

// StartTime is when this process started, in clock ticks since boot, from
// /proc/self/stat. Unlike the wall clock, no clock step can make a later
// host look older, so the CLI can trust it to pick the new host of a reload.
func StartTime() (int64, error) {
	stat, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return 0, err
	}
	// The command name, field 2, is in parentheses and may hold spaces;
	// field 3 is the first after the last ')', and the start time is field 22.
	fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
	if len(fields) < 20 {
		return 0, fmt.Errorf("/proc/self/stat has %d fields after the name", len(fields))
	}
	return strconv.ParseInt(fields[19], 10, 64)
}

func chromeEnded(readErr error) error {
	if errors.Is(readErr, io.EOF) {
		return nil
	}
	return readErr
}

// listen binds and listens at a hidden name in dir, then renames the socket
// to name. A name the CLI sees therefore always has a listener behind it, and
// a refused connection means a dead host.
func listen(dir, name string) (string, *net.UnixListener, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	if err := client.CheckDir(dir); err != nil {
		return "", nil, err
	}
	path, tmp := filepath.Join(dir, name), filepath.Join(dir, "."+name)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: tmp, Net: "unix"})
	if err != nil {
		return "", nil, err
	}
	ln.SetUnlinkOnClose(false)
	if err := os.Rename(tmp, path); err != nil {
		_ = ln.Close()
		_ = os.Remove(tmp)
		return "", nil, err
	}
	return path, ln, nil
}

// Browser names the browser whose process is pid, from the directory of its
// executable: Chrome's channels and Brave's share an executable name and
// differ by directory.
func Browser(pid int) string {
	exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
	if err != nil {
		return "unknown"
	}
	return browserName(exe)
}

func browserName(exe string) string {
	exe = strings.TrimSuffix(exe, " (deleted)")
	dir := filepath.Base(filepath.Dir(exe))
	var name string
	switch {
	case dir == "chrome" || strings.HasPrefix(dir, "chrome-") || strings.HasPrefix(dir, "brave"):
		name = dir
	case strings.Contains(exe, "chromium"):
		name = "chromium"
	default:
		name = filepath.Base(exe)
	}
	// A dot separates the fields of the socket name.
	return strings.ReplaceAll(name, ".", "_")
}

type host struct {
	toChrome io.Writer
	stale    string // why the host cannot serve, or ""
	writeMu  sync.Mutex
	mu       sync.Mutex
	seq      uint64
	pending  map[uint64]chan answer
	// left holds the seq of each call whose caller left before Chrome
	// answered: Chrome may still send its reply.
	left map[uint64]struct{}
	gone error
	// inFlight holds every connection the host accepted and has not yet
	// closed, which Run waits for.
	inFlight     map[net.Conn]struct{}
	inFlightDone sync.WaitGroup
}

// answer is what a call gets: Chrome's reply, or why there is none. With
// callerLeft, no one is there to hear either.
type answer struct {
	reply      proto.Reply
	gone       error
	callerLeft bool
}

func (h *host) readReplies(r io.Reader) error {
	for {
		var reply proto.Reply
		if err := native.Read(r, &reply); err != nil {
			var syntaxErr *json.SyntaxError
			var typeErr *json.UnmarshalTypeError
			if !errors.As(err, &syntaxErr) && !errors.As(err, &typeErr) {
				h.failAll(err)
				return err
			}
			reply = proto.Reply{Seq: reply.Seq, Error: "bad reply from the extension: " + err.Error()}
			// The host numbers calls from 1, so a 0 is a seq that did not decode
			// either, and no one call can be told it was the one.
			if reply.Seq == 0 {
				h.failUnknown(reply.Error)
				continue
			}
		}
		h.mu.Lock()
		ch, ok := h.pending[reply.Seq]
		delete(h.pending, reply.Seq)
		_, left := h.left[reply.Seq]
		delete(h.left, reply.Seq)
		h.mu.Unlock()
		switch {
		case ok:
			ch <- answer{reply: reply}
		case left:
			log.Printf("reply for seq %d, whose caller left: %s", reply.Seq, reply.Error)
		default:
			log.Printf("reply for unknown seq %d: %s", reply.Seq, reply.Error)
		}
	}
}

// failAll ends every pending call with no reply: Chrome is gone, and may or
// may not have carried each one out.
func (h *host) failAll(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.gone = err
	for seq, ch := range h.pending {
		ch <- answer{gone: err}
		delete(h.pending, seq)
	}
}

// failUnknown ends the pending calls when a reply that did not decode named
// no seq. A lone pending call, with no call whose caller left, is the one it
// answered, and gets msg. Otherwise the reply may have been for any, and
// Chrome may still carry each pending call out, so each ends with no reply.
func (h *host) failUnknown(msg string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	lone := len(h.pending) == 1 && len(h.left) == 0
	for seq, ch := range h.pending {
		if lone {
			ch <- answer{reply: proto.Reply{Seq: seq, Error: msg}}
		} else {
			ch <- answer{gone: errors.New(msg)}
		}
	}
	clear(h.pending)
}

// limitLastReplies gives each connection lastReplyWindow to send its request
// and read its reply. Run calls it after Chrome is gone, when no call can
// start any more.
func (h *host) limitLastReplies() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for conn := range h.inFlight {
		_ = conn.SetDeadline(time.Now().Add(lastReplyWindow))
	}
}

// serve answers the one request on conn, which Run put in h.inFlight.
func (h *host) serve(conn net.Conn) {
	defer func() {
		_ = conn.Close()
		h.mu.Lock()
		delete(h.inFlight, conn)
		h.mu.Unlock()
		h.inFlightDone.Done()
	}()
	var req proto.Request
	if err := json.NewDecoder(bufio.NewReader(conn)).Decode(&req); err != nil {
		_ = json.NewEncoder(conn).Encode(proto.Reply{Error: "bad request: " + err.Error()})
		return
	}
	if h.stale != "" {
		_ = json.NewEncoder(conn).Encode(proto.Reply{Error: h.stale})
		return
	}
	// A caller sends one request, so the next read ends only when it closes
	// the connection or its write side, which both count as leaving, or when
	// the deferred Close above ends this call.
	callerLeft := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, conn)
		close(callerLeft)
	}()
	a := h.ask(callerLeft, req)
	switch {
	case a.callerLeft:
		log.Printf("%s: seq %d: the caller left before the reply", req.Cmd, a.reply.Seq)
	case a.gone != nil:
		// No reply at all: Chrome went away, or its reply did not decode and
		// named no seq. A connection closed without a reply tells the caller
		// that the outcome is unknown.
		log.Printf("%s: no reply: %v", req.Cmd, a.gone)
	default:
		_ = json.NewEncoder(conn).Encode(a.reply)
	}
}

// ask relays req to Chrome and waits for its reply. The wait also ends when
// callerLeft closes; Chrome may still carry the request out, and its late
// reply is logged as one for an unknown seq. callerLeft frees a call only
// once its request is written: a call that waits in the write to a Chrome
// that stopped reading the pipe stays held.
func (h *host) ask(callerLeft <-chan struct{}, req proto.Request) answer {
	ch := make(chan answer, 1)
	h.mu.Lock()
	h.seq++
	req.Seq = h.seq
	if gone := h.gone; gone != nil {
		// Nothing is sent, so the call can be told so.
		h.mu.Unlock()
		return answer{reply: proto.Reply{Seq: req.Seq, Error: "chrome went away: " + gone.Error()}}
	}
	h.pending[req.Seq] = ch
	h.mu.Unlock()

	if _, err := native.Encode(req); err != nil {
		h.mu.Lock()
		delete(h.pending, req.Seq)
		h.mu.Unlock()
		return answer{reply: proto.Reply{Seq: req.Seq, Error: err.Error()}}
	}
	h.writeMu.Lock()
	err := native.Write(h.toChrome, req)
	h.writeMu.Unlock()
	if err != nil {
		h.mu.Lock()
		delete(h.pending, req.Seq)
		h.mu.Unlock()
		return answer{gone: err}
	}
	select {
	case a := <-ch:
		return a
	case <-callerLeft:
		h.mu.Lock()
		delete(h.pending, req.Seq)
		h.left[req.Seq] = struct{}{}
		h.mu.Unlock()
		return answer{reply: proto.Reply{Seq: req.Seq}, callerLeft: true}
	}
}
