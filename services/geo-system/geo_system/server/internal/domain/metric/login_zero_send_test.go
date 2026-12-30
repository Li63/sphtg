package metric

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestLoginProductionCodeDoesNotDispatchProbeQuestions is a source-level safety
// guard: login orchestration must never grow back a call that types/sends a
// test question. ProbeQuestion remains in the persisted/API model strictly for
// backward compatibility and must not be populated by production code.
func TestLoginProductionCodeDoesNotDispatchProbeQuestions(t *testing.T) {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve test source path")
	}
	dir := filepath.Dir(thisFile)
	forbiddenCalls := map[string]bool{
		"ProbeSendMessage": true,
		"SetProbeQuestion": true,
	}
	fset := token.NewFileSet()
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			return parseErr
		}
		rel, _ := filepath.Rel(dir, path)
		ast.Inspect(file, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.FuncDecl:
				if n.Name.Name == "ProbeSendMessage" {
					t.Errorf("%s:%d reintroduces forbidden ProbeSendMessage", rel, fset.Position(n.Pos()).Line)
				}
			case *ast.CallExpr:
				if sel, ok := n.Fun.(*ast.SelectorExpr); ok && forbiddenCalls[sel.Sel.Name] {
					t.Errorf("%s:%d login production code calls forbidden %s", rel, fset.Position(n.Pos()).Line, sel.Sel.Name)
				}
			case *ast.AssignStmt:
				for _, lhs := range n.Lhs {
					if sel, ok := lhs.(*ast.SelectorExpr); ok && sel.Sel.Name == "ProbeQuestion" {
						t.Errorf("%s:%d production code assigns ProbeQuestion", rel, fset.Position(n.Pos()).Line)
					}
				}
			case *ast.KeyValueExpr:
				if id, ok := n.Key.(*ast.Ident); ok && id.Name == "ProbeQuestion" {
					t.Errorf("%s:%d production code initializes ProbeQuestion", rel, fset.Position(n.Pos()).Line)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk metric source: %v", err)
	}
}
