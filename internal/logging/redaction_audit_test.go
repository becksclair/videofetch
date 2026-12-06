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

	assertLogViolations(t, violations, []string{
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
	}, 0)
}

func TestAuditCatchesAppendedURLAttributesAndDefaultLoggerChains(t *testing.T) {
	violations, err := auditURLRedactionSource("sample.go", appendAndDefaultLoggerSource)
	if err != nil {
		t.Fatalf("audit append and default logger chains: %v", err)
	}

	assertLogViolations(t, violations, []string{
		"copied_url",
		"feed_url",
		"inline_url",
		"asset_url",
		"direct_url",
		"default_url",
		"handler_url",
		"chained_url",
		"callback_url",
	}, 1)
}

func TestAuditCatchesSelfAppendedParametersAndSameNameCallerSpreads(t *testing.T) {
	violations, err := auditURLRedactionSource("sample.go", selfAppendAndSameNameSource)
	if err != nil {
		t.Fatalf("audit self-append and same-name spreads: %v", err)
	}

	assertLogViolations(t, violations, []string{
		"added_url",
		"kept_url",
		"nested_url",
		"inner_url",
		"spread_url",
		"branch_url",
		"outer_url",
		"shadow_url",
		"var_url",
		"relay_url",
	}, 0)
}

func assertLogViolations(t *testing.T, violations []string, want []string, unauditable int) {
	t.Helper()

	got := make(map[string]int)
	spreads := 0
	for _, violation := range violations {
		if strings.Contains(violation, "not statically auditable") {
			spreads++
			continue
		}

		key, ok := loggedAttrKey(violation)
		if !ok {
			t.Fatalf("unrecognized violation %q", violation)
		}

		got[key]++
	}

	if spreads != unauditable {
		t.Fatalf("expected %d unauditable spreads, got %d in %v", unauditable, spreads, violations)
	}

	if len(got) != len(want) {
		t.Fatalf("expected keys %v, got %d violations: %v", want, len(violations), violations)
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
	file       *ast.File
	rel        string
	slogNames  map[string]bool
	violations []string
}

type funcFrame struct {
	decl *ast.FuncDecl
	lit  *ast.FuncLit
	body *ast.BlockStmt
}

type sliceElems struct {
	exprs    []ast.Expr
	resolved bool
	matched  bool
}

func auditURLRedactionFile(fset *token.FileSet, filename string, file *ast.File) []string {
	audit := &urlAudit{
		fset:      fset,
		file:      file,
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

func (a *urlAudit) walk(node ast.Node, frames []*funcFrame) {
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

			a.walk(fn.Body, appendFrame(frames, &funcFrame{decl: fn, body: fn.Body}))
			return false
		case *ast.FuncLit:
			if fn.Body == nil {
				return false
			}

			a.walk(fn.Body, appendFrame(frames, &funcFrame{lit: fn, body: fn.Body}))
			return false
		case *ast.CallExpr:
			a.auditCall(fn, frames)
			return true
		default:
			return true
		}
	})
}

func appendFrame(frames []*funcFrame, frame *funcFrame) []*funcFrame {
	next := make([]*funcFrame, len(frames)+1)
	copy(next, frames)
	next[len(frames)] = frame
	return next
}

func (a *urlAudit) auditCall(call *ast.CallExpr, frames []*funcFrame) {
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
	seen := map[string]bool{}
	switch kind {
	case slogArgsMixed:
		a.auditMixed(args, ellipsis, frames, call.Pos(), seen)
	case slogArgsAttrs:
		a.auditAttrList(args, ellipsis, frames, call.Pos(), seen)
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

		switch sel.Sel.Name {
		case "With", "WithGroup":
			return a.isLogReceiver(sel.X)
		case "Default", "New":
			return a.isSlogPkg(sel.X)
		default:
			return false
		}
	default:
		return false
	}
}

func (a *urlAudit) isSlogPkg(expr ast.Expr) bool {
	id, ok := expr.(*ast.Ident)
	return ok && a.slogNames[id.Name]
}

func (a *urlAudit) auditMixed(args []ast.Expr, ellipsis bool, frames []*funcFrame, before token.Pos, seen map[string]bool) {
	args = a.flattenSpread(args, ellipsis, frames, before, seen, slogArgsMixed)
	for i := 0; i < len(args); {
		if a.consumeAttr(args[i], frames, before, seen) {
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

func (a *urlAudit) auditAttrList(args []ast.Expr, ellipsis bool, frames []*funcFrame, before token.Pos, seen map[string]bool) {
	args = a.flattenSpread(args, ellipsis, frames, before, seen, slogArgsAttrs)
	for _, arg := range args {
		a.consumeAttr(arg, frames, before, seen)
	}
}

func (a *urlAudit) flattenSpread(args []ast.Expr, ellipsis bool, frames []*funcFrame, before token.Pos, seen map[string]bool, kind slogArgKind) []ast.Expr {
	if !ellipsis || len(args) == 0 {
		return args
	}

	expanded := a.expandSpread(args[len(args)-1], frames, before, seen, kind)
	if !expanded.resolved {
		a.reportUnauditable(args[len(args)-1])
	}

	flat := make([]ast.Expr, 0, len(args)-1+len(expanded.exprs))
	flat = append(flat, args[:len(args)-1]...)
	flat = append(flat, expanded.exprs...)
	return flat
}

func (a *urlAudit) consumeAttr(expr ast.Expr, frames []*funcFrame, before token.Pos, seen map[string]bool) bool {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return a.consumeAttr(e.X, frames, before, seen)
	case *ast.CallExpr:
		return a.consumeAttrCall(e, frames, before, seen)
	case *ast.CompositeLit:
		return a.consumeAttrLit(e)
	default:
		return false
	}
}

func (a *urlAudit) consumeAttrCall(call *ast.CallExpr, frames []*funcFrame, before token.Pos, seen map[string]bool) bool {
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
			a.auditMixed(call.Args[1:], call.Ellipsis.IsValid(), frames, before, seen)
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

func (a *urlAudit) reportUnauditable(expr ast.Expr) {
	pos := a.fset.Position(expr.Pos())
	a.violations = append(a.violations, fmt.Sprintf("%s:%d: spread log arguments are not statically auditable; URL values must be wrapped in logging.RedactURL(...)", a.rel, pos.Line))
}

func (a *urlAudit) expandSpread(expr ast.Expr, frames []*funcFrame, before token.Pos, seen map[string]bool, kind slogArgKind) sliceElems {
	if paren, ok := expr.(*ast.ParenExpr); ok {
		return a.expandSpread(paren.X, frames, before, seen, kind)
	}

	if lit, ok := expr.(*ast.CompositeLit); ok {
		return sliceElems{exprs: compositeElems(lit), resolved: true, matched: true}
	}

	if call, ok := expr.(*ast.CallExpr); ok {
		if part := a.elemsFromAppend(call, "", frames, before, seen, kind); part.matched {
			return part
		}

		return sliceElems{matched: true}
	}

	id, ok := expr.(*ast.Ident)
	if !ok {
		return sliceElems{}
	}

	seenKey := spreadSeenKey(frames, id.Name)
	if seen[seenKey] {
		return sliceElems{resolved: true, matched: true}
	}

	seen[seenKey] = true
	defer delete(seen, seenKey)

	for i := len(frames) - 1; i >= 0; i-- {
		collected := a.collectSliceElems(frames[i].body, id.Name, frames, before, seen, kind)
		if collected.matched {
			if a.paramStillInitial(frames[i], id.Name, before) {
				index, variadic, _ := paramInfo(frames[i].funcType(), id.Name)
				paramPart := a.expandParam(frames[i], id.Name, index, variadic, seen, kind)
				if !paramPart.resolved {
					collected.resolved = false
				}
			}

			return collected
		}

		index, variadic, isParam := paramInfo(frames[i].funcType(), id.Name)
		if !isParam {
			continue
		}

		return a.expandParam(frames[i], id.Name, index, variadic, seen, kind)
	}

	return sliceElems{}
}

func spreadSeenKey(frames []*funcFrame, name string) string {
	if len(frames) == 0 {
		return "file:" + name
	}

	frame := frames[len(frames)-1]
	var pos token.Pos
	switch {
	case frame.decl != nil:
		pos = frame.decl.Pos()
	case frame.lit != nil:
		pos = frame.lit.Pos()
	}

	return fmt.Sprintf("%d:%s", pos, name)
}

func (a *urlAudit) paramStillInitial(frame *funcFrame, name string, before token.Pos) bool {
	if frame == nil || frame.body == nil {
		return false
	}

	if _, _, isParam := paramInfo(frame.funcType(), name); !isParam {
		return false
	}

	return !replacementDominates(frame.body, name, before)
}

func replacementDominates(stmt ast.Stmt, name string, before token.Pos) bool {
	switch node := stmt.(type) {
	case *ast.BlockStmt:
		return blockReplacementDominates(node, name, before)
	case *ast.IfStmt:
		if node.Init != nil && statementReplaces(node.Init, name, true) {
			return true
		}

		if node.Body != nil && containsPos(node.Body, before) {
			return replacementDominates(node.Body, name, before)
		}

		if node.Else != nil && containsPos(node.Else, before) {
			return replacementDominates(node.Else, name, before)
		}

		return false
	case *ast.ForStmt:
		if node.Init != nil && statementReplaces(node.Init, name, true) {
			return true
		}

		if node.Body != nil && containsPos(node.Body, before) {
			return replacementDominates(node.Body, name, before)
		}

		return false
	case *ast.RangeStmt:
		if node.Body != nil && containsPos(node.Body, before) {
			return replacementDominates(node.Body, name, before)
		}

		return false
	case *ast.SwitchStmt:
		if node.Init != nil && statementReplaces(node.Init, name, true) {
			return true
		}

		if node.Body != nil && containsPos(node.Body, before) {
			return caseReplacementDominates(node.Body, name, before)
		}

		return false
	case *ast.TypeSwitchStmt:
		if node.Init != nil && statementReplaces(node.Init, name, true) {
			return true
		}

		if node.Assign != nil && statementReplaces(node.Assign, name, true) {
			return true
		}

		if node.Body != nil && containsPos(node.Body, before) {
			return caseReplacementDominates(node.Body, name, before)
		}

		return false
	case *ast.SelectStmt:
		if node.Body != nil && containsPos(node.Body, before) {
			return caseReplacementDominates(node.Body, name, before)
		}

		return false
	case *ast.AssignStmt:
		return assignReplaces(node, name)
	case *ast.DeclStmt:
		return declReplaces(node, name)
	default:
		return false
	}
}

func blockReplacementDominates(block *ast.BlockStmt, name string, before token.Pos) bool {
	if block == nil {
		return false
	}

	for _, stmt := range block.List {
		if containsPos(stmt, before) {
			return replacementDominates(stmt, name, before)
		}

		if stmt.Pos() < before && statementReplaces(stmt, name, true) {
			return true
		}
	}

	return false
}

func statementReplaces(stmt ast.Stmt, name string, sameBlock bool) bool {
	switch node := stmt.(type) {
	case *ast.AssignStmt:
		if node.Tok == token.DEFINE && !sameBlock {
			return false
		}

		return assignReplaces(node, name)
	case *ast.DeclStmt:
		if !sameBlock {
			return false
		}

		return declReplaces(node, name)
	case *ast.BlockStmt:
		shadowed := false
		for _, inner := range node.List {
			if declaresName(inner, name) {
				shadowed = true
				continue
			}

			if shadowed {
				continue
			}

			if statementReplaces(inner, name, false) {
				return true
			}
		}

		return false
	case *ast.IfStmt:
		return node.Init != nil && statementReplaces(node.Init, name, false)
	case *ast.ForStmt:
		return node.Init != nil && statementReplaces(node.Init, name, false)
	case *ast.SwitchStmt:
		return node.Init != nil && statementReplaces(node.Init, name, false)
	case *ast.TypeSwitchStmt:
		if node.Init != nil && statementReplaces(node.Init, name, false) {
			return true
		}

		return node.Assign != nil && statementReplaces(node.Assign, name, false)
	default:
		return false
	}
}

func caseReplacementDominates(body *ast.BlockStmt, name string, before token.Pos) bool {
	if body == nil {
		return false
	}

	for _, stmt := range body.List {
		if !containsPos(stmt, before) {
			continue
		}

		var statements []ast.Stmt
		switch clause := stmt.(type) {
		case *ast.CaseClause:
			statements = clause.Body
		case *ast.CommClause:
			statements = clause.Body
		default:
			return replacementDominates(stmt, name, before)
		}

		return blockReplacementDominates(&ast.BlockStmt{List: statements}, name, before)
	}

	return false
}

func declaresName(stmt ast.Stmt, name string) bool {
	switch node := stmt.(type) {
	case *ast.AssignStmt:
		if node.Tok != token.DEFINE {
			return false
		}

		for _, lhs := range node.Lhs {
			id, ok := lhs.(*ast.Ident)
			if ok && id.Name == name {
				return true
			}
		}
	case *ast.DeclStmt:
		gen, ok := node.Decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			return false
		}

		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}

			for _, id := range vs.Names {
				if id.Name == name {
					return true
				}
			}
		}
	}

	return false
}

func assignReplaces(assign *ast.AssignStmt, name string) bool {
	if assign == nil || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
		return false
	}

	id, ok := assign.Lhs[0].(*ast.Ident)
	if !ok || id.Name != name {
		return false
	}

	return !readsName(assign.Rhs[0], name)
}

func declReplaces(stmt *ast.DeclStmt, name string) bool {
	gen, ok := stmt.Decl.(*ast.GenDecl)
	if !ok || gen.Tok != token.VAR {
		return false
	}

	for _, spec := range gen.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}

		for i, id := range vs.Names {
			if id.Name != name {
				continue
			}

			if i >= len(vs.Values) || !readsName(vs.Values[i], name) {
				return true
			}
		}
	}

	return false
}

func containsPos(node ast.Node, pos token.Pos) bool {
	return node != nil && node.Pos() <= pos && pos < node.End()
}

func readsName(expr ast.Expr, name string) bool {
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if ok && id.Name == name {
			found = true
			return false
		}

		return !found
	})

	return found
}

func (frame *funcFrame) funcType() *ast.FuncType {
	if frame.decl != nil {
		return frame.decl.Type
	}

	if frame.lit != nil {
		return frame.lit.Type
	}

	return nil
}

func paramInfo(typ *ast.FuncType, name string) (int, bool, bool) {
	if typ == nil || typ.Params == nil {
		return 0, false, false
	}

	index := 0
	for _, field := range typ.Params.List {
		names := field.Names
		if len(names) == 0 {
			names = []*ast.Ident{{Name: ""}}
		}

		_, variadic := field.Type.(*ast.Ellipsis)
		for _, id := range names {
			if id.Name == name {
				return index, variadic, true
			}

			index++
		}
	}

	return 0, false, false
}

func (a *urlAudit) expandParam(frame *funcFrame, name string, index int, variadic bool, seen map[string]bool, kind slogArgKind) sliceElems {
	if frame.decl == nil || frame.decl.Name == nil {
		return sliceElems{}
	}

	cycle := "param:" + frame.decl.Name.Name + ":" + name
	if seen[cycle] {
		return sliceElems{resolved: true, matched: true}
	}

	seen[cycle] = true
	defer delete(seen, cycle)

	found := false
	a.forEachCall(func(call *ast.CallExpr, caller []*funcFrame) {
		if !a.callMatches(call, frame.decl) {
			return
		}

		found = true
		a.auditCallerArgs(call, caller, index, variadic, seen, kind)
	})
	if !found {
		return sliceElems{}
	}

	return sliceElems{resolved: true, matched: true}
}

func (a *urlAudit) forEachCall(fn func(*ast.CallExpr, []*funcFrame)) {
	var walk func(node ast.Node, frames []*funcFrame)
	walk = func(node ast.Node, frames []*funcFrame) {
		if node == nil {
			return
		}

		ast.Inspect(node, func(n ast.Node) bool {
			if n == nil {
				return false
			}

			switch f := n.(type) {
			case *ast.FuncDecl:
				if f.Body == nil {
					return false
				}

				walk(f.Body, appendFrame(frames, &funcFrame{decl: f, body: f.Body}))
				return false
			case *ast.FuncLit:
				if f.Body == nil {
					return false
				}

				walk(f.Body, appendFrame(frames, &funcFrame{lit: f, body: f.Body}))
				return false
			case *ast.CallExpr:
				fn(f, frames)
				return true
			default:
				return true
			}
		})
	}
	walk(a.file, nil)
}

func (a *urlAudit) callMatches(call *ast.CallExpr, decl *ast.FuncDecl) bool {
	if decl == nil || decl.Name == nil {
		return false
	}

	switch fun := call.Fun.(type) {
	case *ast.Ident:
		return decl.Recv == nil && fun.Name == decl.Name.Name
	case *ast.SelectorExpr:
		if fun.Sel.Name != decl.Name.Name || a.isSlogPkg(fun.X) {
			return false
		}

		if decl.Recv == nil {
			_, ok := fun.X.(*ast.Ident)
			return ok
		}

		return true
	default:
		return false
	}
}

func (a *urlAudit) auditCallerArgs(call *ast.CallExpr, frames []*funcFrame, index int, variadic bool, seen map[string]bool, kind slogArgKind) {
	if index > len(call.Args) {
		return
	}

	if !variadic {
		if index >= len(call.Args) {
			return
		}

		if kind == slogArgsAttrs {
			a.auditAttrList([]ast.Expr{call.Args[index]}, true, frames, call.Pos(), seen)
			return
		}

		a.auditMixed([]ast.Expr{call.Args[index]}, true, frames, call.Pos(), seen)
		return
	}

	args := call.Args[index:]
	ellipsis := call.Ellipsis.IsValid() && len(args) > 0
	if kind == slogArgsAttrs {
		a.auditAttrList(args, ellipsis, frames, call.Pos(), seen)
		return
	}

	a.auditMixed(args, ellipsis, frames, call.Pos(), seen)
}

func (a *urlAudit) collectSliceElems(body *ast.BlockStmt, name string, frames []*funcFrame, before token.Pos, seen map[string]bool, kind slogArgKind) sliceElems {
	if body == nil {
		return sliceElems{}
	}

	collected := sliceElems{resolved: true}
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

		var part sliceElems
		switch node := n.(type) {
		case *ast.AssignStmt:
			part = a.elemsFromAssign(node, name, frames, before, seen, kind)
		case *ast.DeclStmt:
			part = a.elemsFromDecl(node, name, frames, before, seen, kind)
		default:
			return true
		}

		if !part.matched {
			return true
		}

		collected.matched = true
		collected.exprs = append(collected.exprs, part.exprs...)
		if !part.resolved {
			collected.resolved = false
		}

		return true
	})

	return collected
}

func (a *urlAudit) elemsFromAssign(assign *ast.AssignStmt, name string, frames []*funcFrame, before token.Pos, seen map[string]bool, kind slogArgKind) sliceElems {
	if len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
		return sliceElems{}
	}

	id, ok := assign.Lhs[0].(*ast.Ident)
	if !ok || id.Name != name {
		return sliceElems{}
	}

	return a.elemsFromValue(assign.Rhs[0], name, frames, before, seen, kind)
}

func (a *urlAudit) elemsFromDecl(stmt *ast.DeclStmt, name string, frames []*funcFrame, before token.Pos, seen map[string]bool, kind slogArgKind) sliceElems {
	gen, ok := stmt.Decl.(*ast.GenDecl)
	if !ok || gen.Tok != token.VAR {
		return sliceElems{}
	}

	collected := sliceElems{resolved: true}
	for _, spec := range gen.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}

		for i, id := range vs.Names {
			if id.Name != name || i >= len(vs.Values) {
				continue
			}

			part := a.elemsFromValue(vs.Values[i], name, frames, before, seen, kind)
			collected.matched = true
			collected.exprs = append(collected.exprs, part.exprs...)
			if !part.resolved {
				collected.resolved = false
			}
		}
	}

	return collected
}

func (a *urlAudit) elemsFromValue(expr ast.Expr, name string, frames []*funcFrame, before token.Pos, seen map[string]bool, kind slogArgKind) sliceElems {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return a.elemsFromValue(e.X, name, frames, before, seen, kind)
	case *ast.CompositeLit:
		return sliceElems{exprs: compositeElems(e), resolved: true, matched: true}
	case *ast.CallExpr:
		if part := a.elemsFromAppend(e, name, frames, before, seen, kind); part.matched {
			return part
		}

		return sliceElems{matched: true}
	default:
		return sliceElems{matched: true}
	}
}

func (a *urlAudit) elemsFromAppend(call *ast.CallExpr, name string, frames []*funcFrame, before token.Pos, seen map[string]bool, kind slogArgKind) sliceElems {
	fun, ok := call.Fun.(*ast.Ident)
	if !ok || fun.Name != "append" || len(call.Args) == 0 {
		return sliceElems{}
	}

	collected := sliceElems{resolved: true, matched: true}
	baseName, baseIsIdent := identName(call.Args[0])
	if !baseIsIdent || baseName != name {
		base := a.expandSpread(call.Args[0], frames, before, seen, kind)
		collected.exprs = append(collected.exprs, base.exprs...)
		if !base.resolved {
			collected.resolved = false
		}
	}

	rest := call.Args[1:]
	if call.Ellipsis.IsValid() && len(rest) > 0 {
		collected.exprs = append(collected.exprs, rest[:len(rest)-1]...)
		spread := a.expandSpread(rest[len(rest)-1], frames, before, seen, kind)
		collected.exprs = append(collected.exprs, spread.exprs...)
		if !spread.resolved {
			collected.resolved = false
		}

		return collected
	}

	collected.exprs = append(collected.exprs, rest...)
	return collected
}

func identName(expr ast.Expr) (string, bool) {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name, true
	case *ast.ParenExpr:
		return identName(e.X)
	default:
		return "", false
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

const appendAndDefaultLoggerSource = `package sample

import (
	"log/slog"

	"videofetch/internal/logging"
)

func copied(raw string, n int) {
	base := []any{"event", "keep"}
	attrs := append(base, "copied_url", raw)
	slog.Info("copied", attrs...)

	s := []any{slog.Int("n", n)}
	rest := []any{"tail", "x"}
	out := append(s, "feed_url", raw, rest...)
	slog.Info("feed", out...)

	slog.Info("inline", append(base, "inline_url", raw)...)

	safeFields := []any{"event", "ok"}
	safeFields = append(safeFields, "stream_url", logging.RedactURL(raw))
	slog.Info("safe append", safeFields...)
}

func emit(extra ...any) {
	fields := []any{"event", "param"}
	fields = append(fields, extra...)
	slog.Info("param", fields...)
}

func logDirect(attrs ...any) {
	slog.Info("direct", attrs...)
}

func callers(raw string, n int, ok bool) {
	emit(slog.Bool("ok", ok), "asset_url", raw)
	emit("portal_url", logging.RedactURL(raw))
	logDirect("direct_url", raw)
	slog.Info("hidden", hidden(raw)...)

	slog.Default().Info("default",
		slog.Int("n", n),
		"default_url", raw,
	)
	slog.New(nil).Error("handler", "handler_url", raw)
	slog.Default().With(slog.Int("n", n), "chained_url", raw).Info("after default")
	slog.New(nil).WithGroup("req").Log(nil, slog.LevelInfo, "grouped", "callback_url", raw)
	slog.New(nil).With("built_url", logging.RedactURL(raw)).Info("safe new")
	slog.Default().Info("safe default", "public_url", logging.RedactURL(raw))
}

func hidden(raw string) []any {
	return []any{"url", raw}
}
`

const selfAppendAndSameNameSource = `package sample

import (
	"log/slog"

	"videofetch/internal/logging"
)

func keep(raw string, extra ...any) {
	extra = append(extra, "added_url", raw)
	slog.Info("self", extra...)
}

func replaced(raw string, extra ...any) {
	extra = []any{"event", "fresh"}
	slog.Info("replaced", extra...)
}

func nested(raw string, extra ...any) {
	extra = append(append(extra, "nested_url", raw), "tail", "x")
	slog.Info("nested", extra...)
}

func spreadInto(raw string, extra ...any) {
	other := []any{"event", "ok"}
	extra = append(other, extra...)
	slog.Info("spread into", extra...)
}

func branched(raw string, extra ...any) {
	if raw == "" {
		extra = []any{"event", "fresh"}
	}

	slog.Info("branched", extra...)
}

func initOverwrite(raw string, extra ...any) {
	if extra = []any{"event", "fresh"}; raw == "" {
		slog.Info("init", extra...)
	}
}

func sameBranch(raw string, extra ...any) {
	if raw == "" {
		extra = []any{"event", "fresh"}
		slog.Info("branch", extra...)
	}
}

func loopInit(raw string, extra ...any) {
	for extra = []any{"event", "fresh"}; false; {
		slog.Info("loop", extra...)
	}
}

func switched(raw string, extra ...any) {
	switch extra = []any{"event", "fresh"}; raw {
	case "x":
		slog.Info("switch", extra...)
	}
}

func shadow(raw string, extra ...any) {
	if raw == "" {
		extra := []any{"event", "inner"}
		slog.Info("inner", extra...)
	}

	slog.Info("outer", extra...)
}

func shadowedAssign(raw string, extra ...any) {
	{
		extra := []any{"event", "inner"}
		extra = []any{"event", "still"}
	}

	slog.Info("after shadow", extra...)
}

func varShadow(raw string, extra ...any) {
	{
		var extra []any
		extra = []any{"event", "inner"}
	}

	slog.Info("after var", extra...)
}

func blockAssign(raw string, extra ...any) {
	{
		extra = []any{"event", "fresh"}
	}

	slog.Info("block assign", extra...)
}

func relay(attrs ...any) {
	slog.Info("relay", attrs...)
}

func callers(raw string) {
	keep(raw, "kept_url", raw)
	keep(raw, "stream_url", logging.RedactURL(raw))
	replaced(raw, "url", raw)
	nested(raw, "inner_url", raw)
	spreadInto(raw, "spread_url", raw)
	branched(raw, "branch_url", raw)
	initOverwrite(raw, "url", raw)
	sameBranch(raw, "url", raw)
	loopInit(raw, "url", raw)
	switched(raw, "url", raw)
	shadow(raw, "outer_url", raw)
	shadowedAssign(raw, "shadow_url", raw)
	varShadow(raw, "var_url", raw)
	blockAssign(raw, "url", raw)

	attrs := []any{"relay_url", raw}
	relay(attrs...)

	safe := []any{"public_url", logging.RedactURL(raw)}
	relay(safe...)
}
`
