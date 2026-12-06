package logging

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestURLAttributesAreRedactedInLogs(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}

	violations, err := auditURLRedactionInRepo(repoRoot)
	if err != nil {
		t.Fatalf("audit URL redaction: %v", err)
	}

	for _, violation := range violations {
		t.Error(violation)
	}
}

func auditURLRedactionInRepo(repoRoot string) ([]string, error) {
	fset := token.NewFileSet()
	var violations []string

	for _, root := range []string{"cmd", "internal"} {
		absDir := filepath.Join(repoRoot, root)
		err := filepath.WalkDir(absDir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}

			if d.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, "_templ.go") {
				return nil
			}

			file, parseErr := parser.ParseFile(fset, path, nil, 0)
			if parseErr != nil {
				return parseErr
			}

			rel, err := filepath.Rel(repoRoot, path)
			if err != nil {
				rel = path
			}

			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}

				attrStart, ok := slogCallAttrStart(call)
				if !ok || attrStart >= len(call.Args) {
					return true
				}

				args := call.Args[attrStart:]
				for i := 0; i < len(args); {
					if key, val, isTypedAttr := extractTypedSlogAttr(args[i]); isTypedAttr {
						if isURLAttrKey(key) && !isRedactedURLExpr(val) {
							pos := fset.Position(val.Pos())
							violations = append(violations, fmt.Sprintf("%s:%d: log attribute %q must wrap its value in logging.RedactURL(...)", rel, pos.Line, key))
						}

						i++
						continue
					}

					if i+1 >= len(args) {
						break
					}

					if key, ok := stringLiteralValue(args[i]); ok && isURLAttrKey(key) {
						val := args[i+1]
						if !isRedactedURLExpr(val) {
							pos := fset.Position(val.Pos())
							violations = append(violations, fmt.Sprintf("%s:%d: log attribute %q must wrap its value in logging.RedactURL(...)", rel, pos.Line, key))
						}
					}

					i += 2
				}

				return true
			})

			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	return violations, nil
}

func slogCallAttrStart(call *ast.CallExpr) (int, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return 0, false
	}

	recv, ok := sel.X.(*ast.Ident)
	if !ok || (recv.Name != "slog" && recv.Name != "Logger") {
		return 0, false
	}

	switch sel.Sel.Name {
	case "Debug", "Info", "Warn", "Error":
		return 1, true
	case "DebugContext", "InfoContext", "WarnContext", "ErrorContext":
		return 2, true
	default:
		return 0, false
	}
}

func extractTypedSlogAttr(expr ast.Expr) (string, ast.Expr, bool) {
	call, ok := expr.(*ast.CallExpr)
	if !ok || len(call.Args) != 2 {
		return "", nil, false
	}

	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", nil, false
	}

	recv, ok := sel.X.(*ast.Ident)
	if !ok || recv.Name != "slog" {
		return "", nil, false
	}

	if sel.Sel.Name != "String" && sel.Sel.Name != "Any" {
		return "", nil, false
	}

	key, ok := stringLiteralValue(call.Args[0])
	if !ok {
		return "", nil, false
	}

	return key, call.Args[1], true
}

func stringLiteralValue(expr ast.Expr) (string, bool) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}

	val, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", false
	}

	return val, true
}

func isRedactedURLExpr(expr ast.Expr) bool {
	if lit, ok := stringLiteralValue(expr); ok && lit == "" {
		return true
	}

	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}

	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return fn.Name == "RedactURL"
	case *ast.SelectorExpr:
		return fn.Sel.Name == "RedactURL"
	default:
		return false
	}
}
