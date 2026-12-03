package chromectl

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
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

// parseDir parses every non-test Go file under dir.
func parseDir(t *testing.T, fset *token.FileSet, dir string) []*ast.File {
	t.Helper()
	var files []*ast.File
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		files = append(files, file)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// cmdConstants are the values of the Cmd constants in internal/proto, read
// from the source so a new constant joins the check without an edit here.
func cmdConstants(t *testing.T) map[string]string {
	t.Helper()
	consts := map[string]string{}
	for _, file := range parseDir(t, token.NewFileSet(), "internal/proto") {
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				spec := spec.(*ast.ValueSpec)
				for i, name := range spec.Names {
					if !strings.HasPrefix(name.Name, "Cmd") {
						continue
					}
					var lit *ast.BasicLit
					if i < len(spec.Values) {
						lit, _ = spec.Values[i].(*ast.BasicLit)
					}
					if lit == nil || lit.Kind != token.STRING {
						t.Fatalf("proto.%s is not a string literal; this test reads each Cmd constant's value from the source", name.Name)
					}
					consts[name.Name], _ = strconv.Unquote(lit.Value)
				}
			}
		}
	}
	if len(consts) == 0 {
		t.Fatal("no Cmd constant in internal/proto")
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

// isCmdConstant reports whether e, in a file of package pkg, names a Cmd
// constant of internal/proto.
func isCmdConstant(pkg string, e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.SelectorExpr:
		x, ok := e.X.(*ast.Ident)
		return ok && x.Name == "proto" && strings.HasPrefix(e.Sel.Name, "Cmd")
	case *ast.Ident:
		return pkg == "proto" && strings.HasPrefix(e.Name, "Cmd")
	}
	return false
}

func TestGoSetsCmdOnlyToACmdConstant(t *testing.T) {
	fset := token.NewFileSet()
	for _, dir := range []string{"cmd", "internal"} {
		for _, file := range parseDir(t, fset, dir) {
			ast.Inspect(file, func(n ast.Node) bool {
				var values []ast.Expr
				switch n := n.(type) {
				case *ast.KeyValueExpr:
					if key, ok := n.Key.(*ast.Ident); ok && key.Name == "Cmd" {
						values = append(values, n.Value)
					}
				case *ast.AssignStmt:
					for i, lhs := range n.Lhs {
						if sel, ok := lhs.(*ast.SelectorExpr); ok && sel.Sel.Name == "Cmd" && len(n.Rhs) == len(n.Lhs) {
							values = append(values, n.Rhs[i])
						}
					}
				}
				for _, value := range values {
					if !isCmdConstant(file.Name.Name, value) {
						t.Errorf("%s sets Cmd to something other than a Cmd constant of internal/proto, which TestTheExtensionImplementsEveryCmdConstant checks against extension/background.js", fset.Position(value.Pos()))
					}
				}
				return true
			})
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
