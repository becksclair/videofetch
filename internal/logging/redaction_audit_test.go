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

func TestAuditCatchesMixedSlogKeyValueAndAttrArguments(t *testing.T) {
	violations, err := auditURLRedactionSource("sample.go", mixedSlogArgumentSource)
	if err != nil {
		t.Fatalf("audit mixed slog arguments: %v", err)
	}

	got := make(map[string]int)
	for _, violation := range violations {
		key, ok := loggedAttrKey(violation)
		if !ok {
			t.Fatalf("unrecognized violation %q", violation)
		}

		got[key]++
	}

	want := []string{
		"url",
		"page_url",
		"mirror_url",
		"source_url",
		"referrer_url",
		"download_url",
		"media_url",
		"thumbnail_url",
		"host_url",
		"caption_url",
		"replay_url",
		"origin_url",
	}
	if len(violations) != len(want) {
		t.Fatalf("expected %d violations %v, got %d: %v", len(want), want, len(violations), violations)
	}

	for _, key := range want {
		if got[key] != 1 {
			t.Fatalf("expected one violation for %q, got %d in %v", key, got[key], violations)
		}
	}
}

func loggedAttrKey(violation string) (string, bool) {
	const marker = `log attribute "`
	start := strings.Index(violation, marker)
	if start < 0 {
		return "", false
	}

	rest := violation[start+len(marker):]
	end := strings.Index(rest, `"`)
	if end < 0 {
		return "", false
	}

	return rest[:end], true
}

func auditURLRedactionInRepo(repoRoot string) ([]string, error) {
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

			fset := token.NewFileSet()
			file, parseErr := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if parseErr != nil {
				return parseErr
			}

			rel, relErr := filepath.Rel(repoRoot, path)
			if relErr != nil {
				rel = path
			}

			violations = append(violations, auditURLRedactionFile(fset, rel, file)...)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	return violations, nil
}

func auditURLRedactionSource(filename, src string) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}

	return auditURLRedactionFile(fset, filename, file), nil
}

type urlAudit struct {
	fset       *token.FileSet
	rel        string
	slogNames  map[string]bool
	violations []string
}

func auditURLRedactionFile(fset *token.FileSet, filename string, file *ast.File) []string {
	audit := &urlAudit{
		fset:      fset,
		rel:       filename,
		slogNames: slogPackageNames(file),
	}
	audit.walk(file, nil)
	return audit.violations
}

func slogPackageNames(file *ast.File) map[string]bool {
	names := make(map[string]bool)
	for _, imp := range file.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil || path != "log/slog" {
			continue
		}

		if imp.Name == nil {
			names["slog"] = true
			continue
		}

		if imp.Name.Name == "." || imp.Name.Name == "_" {
			continue
		}

		names[imp.Name.Name] = true
	}

	return names
}

func (a *urlAudit) walk(node ast.Node, bodies []*ast.BlockStmt) {
	if node == nil {
		return
	}

	ast.Inspect(node, func(n ast.Node) bool {
		if n == nil {
			return false
		}

		switch fn := n.(type) {
		case *ast.FuncDecl:
			if fn.Body == nil {
				return false
			}

			a.walk(fn.Body, appendBody(bodies, fn.Body))
			return false
		case *ast.FuncLit:
			if fn.Body == nil {
				return false
			}

			a.walk(fn.Body, appendBody(bodies, fn.Body))
			return false
		case *ast.CallExpr:
			a.auditCall(fn, bodies)
			return true
		default:
			return true
		}
	})
}

func appendBody(bodies []*ast.BlockStmt, body *ast.BlockStmt) []*ast.BlockStmt {
	next := make([]*ast.BlockStmt, len(bodies)+1)
	copy(next, bodies)
	next[len(bodies)] = body
	return next
}

func (a *urlAudit) auditCall(call *ast.CallExpr, bodies []*ast.BlockStmt) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || !a.isLogReceiver(sel.X) {
		return
	}

	start, kind, ok := logArgKind(sel.Sel.Name)
	if !ok || start > len(call.Args) {
		return
	}

	args := call.Args[start:]
	ellipsis := call.Ellipsis.IsValid() && len(args) > 0
	switch kind {
	case slogArgsMixed:
		a.auditMixed(args, ellipsis, bodies, call.Pos())
	case slogArgsAttrs:
		a.auditAttrList(args, ellipsis, bodies, call.Pos())
	}
}

type slogArgKind int

const (
	slogArgsMixed slogArgKind = iota
	slogArgsAttrs
)

func logArgKind(name string) (int, slogArgKind, bool) {
	switch name {
	case "Debug", "Info", "Warn", "Error":
		return 1, slogArgsMixed, true
	case "DebugContext", "InfoContext", "WarnContext", "ErrorContext":
		return 2, slogArgsMixed, true
	case "Log":
		return 3, slogArgsMixed, true
	case "LogAttrs":
		return 3, slogArgsAttrs, true
	case "With":
		return 0, slogArgsMixed, true
	default:
		return 0, slogArgsMixed, false
	}
}

func (a *urlAudit) isLogReceiver(expr ast.Expr) bool {
	switch x := expr.(type) {
	case *ast.Ident:
		return a.slogNames[x.Name] || x.Name == "Logger"
	case *ast.SelectorExpr:
		return x.Sel.Name == "Logger"
	case *ast.ParenExpr:
		return a.isLogReceiver(x.X)
	case *ast.CallExpr:
		sel, ok := x.Fun.(*ast.SelectorExpr)
		if !ok {
			return false
		}

		if sel.Sel.Name != "With" && sel.Sel.Name != "WithGroup" {
			return false
		}

		return a.isLogReceiver(sel.X)
	default:
		return false
	}
}

func (a *urlAudit) isSlogPkg(expr ast.Expr) bool {
	id, ok := expr.(*ast.Ident)
	return ok && a.slogNames[id.Name]
}

func (a *urlAudit) auditMixed(args []ast.Expr, ellipsis bool, bodies []*ast.BlockStmt, before token.Pos) {
	args = a.flattenSpread(args, ellipsis, bodies, before)
	for i := 0; i < len(args); {
		if a.consumeAttr(args[i], bodies, before) {
			i++
			continue
		}

		if i+1 >= len(args) {
			return
		}

		a.auditKeyValue(args[i], args[i+1])
		i += 2
	}
}

func (a *urlAudit) auditAttrList(args []ast.Expr, ellipsis bool, bodies []*ast.BlockStmt, before token.Pos) {
	args = a.flattenSpread(args, ellipsis, bodies, before)
	for _, arg := range args {
		a.consumeAttr(arg, bodies, before)
	}
}

func (a *urlAudit) flattenSpread(args []ast.Expr, ellipsis bool, bodies []*ast.BlockStmt, before token.Pos) []ast.Expr {
	if !ellipsis || len(args) == 0 {
		return args
	}

	expanded := a.expandSpread(args[len(args)-1], bodies, before, map[string]bool{})
	flat := make([]ast.Expr, 0, len(args)-1+len(expanded))
	flat = append(flat, args[:len(args)-1]...)
	flat = append(flat, expanded...)
	return flat
}

func (a *urlAudit) consumeAttr(expr ast.Expr, bodies []*ast.BlockStmt, before token.Pos) bool {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return a.consumeAttr(e.X, bodies, before)
	case *ast.CallExpr:
		return a.consumeAttrCall(e, bodies, before)
	case *ast.CompositeLit:
		return a.consumeAttrLit(e)
	default:
		return false
	}
}

func (a *urlAudit) consumeAttrCall(call *ast.CallExpr, bodies []*ast.BlockStmt, before token.Pos) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || !a.isSlogPkg(sel.X) {
		return false
	}

	switch sel.Sel.Name {
	case "Any", "Bool", "Duration", "Float64", "Int", "Int64", "String", "Time", "Uint64":
		if len(call.Args) >= 2 {
			a.auditKeyValue(call.Args[0], call.Args[1])
		}

		return true
	case "Group":
		if len(call.Args) > 1 {
			a.auditMixed(call.Args[1:], call.Ellipsis.IsValid(), bodies, before)
		}

		return true
	default:
		return false
	}
}

func (a *urlAudit) consumeAttrLit(lit *ast.CompositeLit) bool {
	if !a.isSlogAttrType(lit.Type) {
		return false
	}

	if len(lit.Elts) == 2 {
		if _, kv := lit.Elts[0].(*ast.KeyValueExpr); !kv {
			a.auditKeyValue(lit.Elts[0], lit.Elts[1])
			return true
		}
	}

	var keyExpr, valExpr ast.Expr
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}

		id, ok := kv.Key.(*ast.Ident)
		if !ok {
			continue
		}

		switch id.Name {
		case "Key":
			keyExpr = kv.Value
		case "Value":
			valExpr = kv.Value
		}
	}

	if keyExpr != nil && valExpr != nil {
		a.auditKeyValue(keyExpr, valExpr)
	}

	return true
}

func (a *urlAudit) isSlogAttrType(expr ast.Expr) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "Attr" && a.isSlogPkg(sel.X)
}

func (a *urlAudit) auditKeyValue(keyExpr, valExpr ast.Expr) {
	key, ok := stringLiteralValue(keyExpr)
	if !ok || !isURLAttrKey(key) || isRedactedURLExpr(valExpr) {
		return
	}

	pos := a.fset.Position(valExpr.Pos())
	a.violations = append(a.violations, fmt.Sprintf("%s:%d: log attribute %q must wrap its value in logging.RedactURL(...)", a.rel, pos.Line, key))
}

func (a *urlAudit) expandSpread(expr ast.Expr, bodies []*ast.BlockStmt, before token.Pos, seen map[string]bool) []ast.Expr {
	if paren, ok := expr.(*ast.ParenExpr); ok {
		return a.expandSpread(paren.X, bodies, before, seen)
	}

	if lit, ok := expr.(*ast.CompositeLit); ok {
		return compositeElems(lit)
	}

	id, ok := expr.(*ast.Ident)
	if !ok || seen[id.Name] {
		return nil
	}

	seen[id.Name] = true
	defer delete(seen, id.Name)

	var out []ast.Expr
	for _, body := range bodies {
		out = append(out, a.collectSliceElems(body, id.Name, bodies, before, seen)...)
	}

	return out
}

func (a *urlAudit) collectSliceElems(body *ast.BlockStmt, name string, bodies []*ast.BlockStmt, before token.Pos, seen map[string]bool) []ast.Expr {
	if body == nil {
		return nil
	}

	var out []ast.Expr
	ast.Inspect(body, func(n ast.Node) bool {
		if n == nil {
			return false
		}

		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}

		if n != body && n.Pos() >= before {
			return false
		}

		switch node := n.(type) {
		case *ast.AssignStmt:
			out = append(out, a.elemsFromAssign(node, name, bodies, before, seen)...)
		case *ast.DeclStmt:
			out = append(out, a.elemsFromDecl(node, name, bodies, before, seen)...)
		}

		return true
	})

	return out
}

func (a *urlAudit) elemsFromAssign(assign *ast.AssignStmt, name string, bodies []*ast.BlockStmt, before token.Pos, seen map[string]bool) []ast.Expr {
	if len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
		return nil
	}

	id, ok := assign.Lhs[0].(*ast.Ident)
	if !ok || id.Name != name {
		return nil
	}

	return a.elemsFromValue(assign.Rhs[0], name, bodies, before, seen)
}

func (a *urlAudit) elemsFromDecl(stmt *ast.DeclStmt, name string, bodies []*ast.BlockStmt, before token.Pos, seen map[string]bool) []ast.Expr {
	gen, ok := stmt.Decl.(*ast.GenDecl)
	if !ok || gen.Tok != token.VAR {
		return nil
	}

	var out []ast.Expr
	for _, spec := range gen.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}

		for i, id := range vs.Names {
			if id.Name != name || i >= len(vs.Values) {
				continue
			}

			out = append(out, a.elemsFromValue(vs.Values[i], name, bodies, before, seen)...)
		}
	}

	return out
}

func (a *urlAudit) elemsFromValue(expr ast.Expr, name string, bodies []*ast.BlockStmt, before token.Pos, seen map[string]bool) []ast.Expr {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return a.elemsFromValue(e.X, name, bodies, before, seen)
	case *ast.CompositeLit:
		return compositeElems(e)
	case *ast.CallExpr:
		fun, ok := e.Fun.(*ast.Ident)
		if !ok || fun.Name != "append" || len(e.Args) == 0 {
			return nil
		}

		recv, ok := e.Args[0].(*ast.Ident)
		if !ok || recv.Name != name {
			return nil
		}

		if e.Ellipsis.IsValid() {
			return a.expandSpread(e.Args[len(e.Args)-1], bodies, before, seen)
		}

		return e.Args[1:]
	default:
		return nil
	}
}

func compositeElems(lit *ast.CompositeLit) []ast.Expr {
	elems := make([]ast.Expr, 0, len(lit.Elts))
	for _, elt := range lit.Elts {
		if kv, ok := elt.(*ast.KeyValueExpr); ok {
			elems = append(elems, kv.Value)
			continue
		}

		elems = append(elems, elt)
	}

	return elems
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
	if expr == nil {
		return false
	}

	if paren, ok := expr.(*ast.ParenExpr); ok {
		return isRedactedURLExpr(paren.X)
	}

	if lit, ok := stringLiteralValue(expr); ok && lit == "" {
		return true
	}

	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}

	if isRedactURLFun(call.Fun) {
		return true
	}

	return len(call.Args) == 1 && isRedactedURLExpr(call.Args[0])
}

func isRedactURLFun(fun ast.Expr) bool {
	switch fn := fun.(type) {
	case *ast.Ident:
		return fn.Name == "RedactURL"
	case *ast.SelectorExpr:
		return fn.Sel.Name == "RedactURL"
	default:
		return false
	}
}

const mixedSlogArgumentSource = `package sample

import (
	"log/slog"

	"videofetch/internal/logging"
)

func mixed(raw string, n int, ok bool) {
	slog.Info("shifted",
		slog.Int("count", n),
		"url", raw,
	)
	slog.Warn("after bool",
		slog.Bool("ok", ok),
		"page_url", raw,
	)
	slog.Warn("after any",
		slog.Any("n", n),
		"mirror_url", raw,
	)
	slog.Error("group",
		slog.Group("req",
			slog.Int("n", n),
			"source_url", raw,
		),
		"referrer_url", raw,
	)
	slog.Log(nil, slog.LevelInfo, "log",
		slog.Int("n", n),
		"download_url", raw,
	)
	slog.LogAttrs(nil, slog.LevelInfo, "attrs",
		slog.String("media_url", raw),
		slog.Attr{Key: "thumbnail_url", Value: slog.StringValue(raw)},
	)
	logging.Logger.With(
		slog.Int("n", n),
		"host_url", raw,
	).Info("chained", "url", logging.RedactURL(raw))
	Logger.Log(nil, slog.LevelInfo, "bare",
		slog.Duration("elapsed", 0),
		"origin_url", raw,
	)

	args := []any{slog.Int("bytes", n), "caption_url", raw}
	slog.Debug("spread", args...)

	replay := []slog.Attr{slog.String("replay_url", raw)}
	slog.LogAttrs(nil, slog.LevelInfo, "spread attrs", replay...)

	slog.Info("safe",
		slog.Int("count", n),
		"url", logging.RedactURL(raw),
		slog.Group("req", "source_url", logging.RedactURL(raw)),
	)
	slog.LogAttrs(nil, slog.LevelInfo, "safe attr",
		slog.Attr{Key: "thumbnail_url", Value: slog.StringValue(logging.RedactURL(raw))},
	)
	logging.Logger.With("host_url", logging.RedactURL(raw))
	safe := []any{slog.Bool("ok", ok), "download_url", logging.RedactURL(raw)}
	slog.Info("safe spread", safe...)
}
`
