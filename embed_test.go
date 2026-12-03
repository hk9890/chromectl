package chromectl

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/hk9890/chromectl/internal/proto"
)

func backgroundJS(t *testing.T) string {
	t.Helper()
	src, err := Extension.ReadFile("extension/background.js")
	if err != nil {
		t.Fatal(err)
	}
	return string(src)
}

// cmdConstants are the values of the Cmd constants in internal/proto, read
// from the source so a new constant joins the check without an edit here.
func cmdConstants(t *testing.T) map[string]string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "internal/proto/proto.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	consts := map[string]string{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			for i, name := range spec.(*ast.ValueSpec).Names {
				if !strings.HasPrefix(name.Name, "Cmd") {
					continue
				}
				value, err := strconv.Unquote(spec.(*ast.ValueSpec).Values[i].(*ast.BasicLit).Value)
				if err != nil {
					t.Fatal(err)
				}
				consts[name.Name] = value
			}
		}
	}
	if len(consts) == 0 {
		t.Fatal("no Cmd constant in internal/proto/proto.go")
	}
	return consts
}

func TestTheExtensionImplementsEveryCmdConstant(t *testing.T) {
	block := regexp.MustCompile(`(?s)\nconst commands = \{\n(.*?)\n\};`).FindStringSubmatch(backgroundJS(t))
	if block == nil {
		t.Fatal("no `const commands = {...};` in extension/background.js")
	}
	implemented := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^  async "?([\w-]+)"?\(`).FindAllStringSubmatch(block[1], -1) {
		implemented[m[1]] = true
	}
	for name, cmd := range cmdConstants(t) {
		if !implemented[cmd] {
			t.Errorf("proto.%s is %q, but `commands` in extension/background.js has no key in the form `  async name(` or `  async \"name\"(`; see docs/CODING.md \"Two files must agree\"", name, cmd)
		}
	}
}

func TestGoSendsCommandsOnlyThroughCmdConstants(t *testing.T) {
	literal := regexp.MustCompile(`\bCmd\s*(:|=|==|!=)\s*"`)
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if literal.Match(src) {
				t.Errorf("%s sets Cmd to a string literal; use a Cmd constant from internal/proto, which TestTheExtensionImplementsEveryCmdConstant checks", path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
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
