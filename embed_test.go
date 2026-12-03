package chromectl

import (
	"regexp"
	"strings"
	"testing"

	"github.com/hk9890/chromectl/internal/proto"
)

// sentCommands are the Cmd values the Go side sends: the CLI's in
// cmd/chromectl, and identify from internal/hostd.
var sentCommands = []string{"identify", "list", "activate", "open", "close", "groups", "activate-group", "add-to-group"}

func backgroundJS(t *testing.T) string {
	t.Helper()
	src, err := Extension.ReadFile("extension/background.js")
	if err != nil {
		t.Fatal(err)
	}
	return string(src)
}

func TestTheExtensionImplementsEveryCommandGoSends(t *testing.T) {
	block := regexp.MustCompile(`(?s)\nconst commands = \{\n(.*?)\n\};`).FindStringSubmatch(backgroundJS(t))
	if block == nil {
		t.Fatal("no `const commands = {...};` in extension/background.js")
	}
	implemented := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^  async "?([\w-]+)"?\(`).FindAllStringSubmatch(block[1], -1) {
		implemented[m[1]] = true
	}
	for _, cmd := range sentCommands {
		if !implemented[cmd] {
			t.Errorf("Go sends %q, but `commands` in extension/background.js has no key in the form `  async name(` or `  async \"name\"(`; see docs/CODING.md \"Two files must agree\"", cmd)
		}
	}
}

func TestTheExtensionConnectsToTheHostName(t *testing.T) {
	src := backgroundJS(t)
	if !strings.Contains(src, "chrome.runtime.connectNative(HOST)") {
		t.Error("extension/background.js connects with something other than connectNative(HOST)")
	}
	m := regexp.MustCompile(`\nconst HOST = "([^"]*)";`).FindStringSubmatch(src)
	if m == nil {
		t.Fatal(`no const HOST = "..."; in extension/background.js`)
	}
	if m[1] != proto.HostName {
		t.Fatalf("HOST in extension/background.js is %q, proto.HostName is %q; Chrome finds no host unless they match", m[1], proto.HostName)
	}
}
