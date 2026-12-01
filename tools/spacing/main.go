package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	templparser "github.com/a-h/templ/parser/v2"
)

// Violation describes a missing semantic blank line in a source file.
type Violation struct {
	File   string
	Line   int
	Reason string
}

var defaultRoots = []string{"cmd", "internal", "tools"}

func main() {
	write := flag.Bool("w", false, "write semantic spacing fixes to source files")
	check := flag.Bool("check", false, "exit non-zero when semantic spacing is missing")
	flag.Parse()

	if !*write && !*check {
		*check = true
	}

	roots := flag.Args()
	if len(roots) == 0 {
		roots = defaultRoots
	}

	files, err := collectFiles(roots)
	if err != nil {
		fmt.Fprintf(os.Stderr, "spacing: %v\n", err)
		os.Exit(2)
	}

	var violations []Violation
	for _, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "spacing: read %s: %v\n", path, err)
			os.Exit(2)
		}

		var formatted []byte
		var fileViolations []Violation

		switch filepath.Ext(path) {
		case ".go":
			formatted, fileViolations, err = formatGoSource(path, src)
		case ".templ":
			formatted, fileViolations, err = formatTemplSource(path, src)
		default:
			continue
		}

		if err != nil {
			fmt.Fprintf(os.Stderr, "spacing: %s: %v\n", path, err)
			os.Exit(2)
		}

		if len(fileViolations) == 0 {
			continue
		}

		if *write {
			if err := os.WriteFile(path, formatted, 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "spacing: write %s: %v\n", path, err)
				os.Exit(2)
			}
		} else {
			violations = append(violations, fileViolations...)
		}
	}

	if *check && len(violations) > 0 {
		for _, v := range violations {
			fmt.Fprintf(os.Stderr, "%s:%d: missing blank line (%s)\n", v.File, v.Line, v.Reason)
		}

		os.Exit(1)
	}
}

func collectFiles(roots []string) ([]string, error) {
	var files []string

	for _, root := range roots {
		info, err := os.Stat(root)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}

			return nil, err
		}

		if !info.IsDir() {
			if isSupportedFile(root) {
				files = append(files, root)
			}

			continue
		}

		err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}

			if d.IsDir() {
				name := d.Name()
				if name == ".git" || name == "node_modules" || name == "dist" {
					return filepath.SkipDir
				}

				return nil
			}

			if isSupportedFile(path) {
				files = append(files, path)
			}

			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	sort.Strings(files)

	return files, nil
}

func isSupportedFile(path string) bool {
	if strings.HasSuffix(path, "_templ.go") {
		return false
	}

	ext := filepath.Ext(path)

	return ext == ".go" || ext == ".templ"
}

func isGeneratedGoFile(src []byte) bool {
	head := src
	if len(head) > 512 {
		head = head[:512]
	}

	text := string(head)

	return strings.Contains(text, "Code generated") && strings.Contains(text, "DO NOT EDIT.")
}

func isControlBlock(stmt ast.Stmt) bool {
	switch stmt.(type) {
	case *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt:
		return true
	default:
		return false
	}
}

func formatGoSource(filename string, src []byte) ([]byte, []Violation, error) {
	if isGeneratedGoFile(src) {
		return src, nil, nil
	}

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, parser.ParseComments)
	if err != nil {
		return nil, nil, err
	}

	lineOffsets := computeLineOffsets(src)
	insertLines := make(map[int]string)

	checkList := func(stmts []ast.Stmt) {
		for i := 0; i+1 < len(stmts); i++ {
			prev := stmts[i]
			next := stmts[i+1]
			if !isControlBlock(prev) {
				continue
			}

			prevEnd := prev.End()
			prevEndLine := fset.PositionFor(prevEnd, false).Line
			nextLine := fset.PositionFor(next.Pos(), false).Line
			targetLine := nextLine

			for _, cg := range file.Comments {
				if cg.Pos() <= prevEnd {
					continue
				}

				if cg.End() >= next.Pos() {
					break
				}

				cgStartLine := fset.PositionFor(cg.Pos(), false).Line
				cgEndLine := fset.PositionFor(cg.End(), false).Line
				if cgStartLine <= prevEndLine {
					if cgEndLine > prevEndLine {
						prevEndLine = cgEndLine
					}

					continue
				}

				if cgStartLine < targetLine {
					targetLine = cgStartLine
				}

				break
			}

			if prevEndLine < nextLine && targetLine-prevEndLine < 2 {
				insertLines[prevEndLine+1] = "after control-flow block"
			}
		}
	}

	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.BlockStmt:
			checkList(node.List)
		case *ast.CaseClause:
			checkList(node.Body)
		case *ast.CommClause:
			checkList(node.Body)
		}

		return true
	})

	formatted, violations := applyInsertions(filename, src, lineOffsets, insertLines)

	return formatted, violations, nil
}

type templNodeKind int

const (
	templOther templNodeKind = iota
	templHeading
	templLandmark
	templLabel
	templControl
	templControlBlock
)

func formatTemplSource(filename string, src []byte) ([]byte, []Violation, error) {
	tf, err := templparser.ParseString(string(src))
	if err != nil {
		return nil, nil, err
	}

	lineOffsets := computeLineOffsets(src)
	insertLines := make(map[int]string)

	var visitNodes func(nodes []templparser.Node, verbatim bool)
	visitNodes = func(nodes []templparser.Node, verbatim bool) {
		if verbatim {
			return
		}

		var prevNode templparser.Node
		pendingCommentStart := 0

		for _, n := range nodes {
			switch node := n.(type) {
			case *templparser.Whitespace:
				continue
			case *templparser.GoComment:
				line := byteOffsetLine(lineOffsets, int(node.Range.From.Index))
				if pendingCommentStart == 0 && line > 0 {
					pendingCommentStart = line
				}

				continue
			case *templparser.HTMLComment:
				line := byteOffsetLine(lineOffsets, int(node.Range.From.Index))
				if pendingCommentStart == 0 && line > 0 {
					pendingCommentStart = line
				}

				continue
			case *templparser.Text:
				if strings.TrimSpace(node.Value) == "" {
					continue
				}
			}

			if prevNode != nil {
				prevRange, prevOK := templNodeRange(src, prevNode)
				nextRange, nextOK := templNodeRange(src, n)
				if prevOK && nextOK {
					prevEndLine := rangeEndLine(src, lineOffsets, prevRange)
					nextStartLine := byteOffsetLine(lineOffsets, int(nextRange.From.Index))
					targetLine := nextStartLine
					if pendingCommentStart > prevEndLine && pendingCommentStart < targetLine {
						targetLine = pendingCommentStart
					}

					if prevEndLine > 0 && nextStartLine > prevEndLine && targetLine-prevEndLine < 2 {
						if reason := templTransitionReason(classifyTemplNode(prevNode), classifyTemplNode(n)); reason != "" {
							insertLines[prevEndLine+1] = reason
						}
					}
				}
			}

			prevNode = n
			pendingCommentStart = 0

			switch node := n.(type) {
			case *templparser.Element:
				lower := strings.ToLower(node.Name)
				isVerbatim := lower == "pre" || lower == "code" || lower == "textarea" || lower == "script" || lower == "style" || lower == "label"
				visitNodes(node.Children, isVerbatim)
			case *templparser.IfExpression:
				visitNodes(node.Then, false)
				for _, ei := range node.ElseIfs {
					visitNodes(ei.Then, false)
				}

				visitNodes(node.Else, false)
			case *templparser.ForExpression:
				visitNodes(node.Children, false)
			case *templparser.SwitchExpression:
				for _, c := range node.Cases {
					visitNodes(c.Children, false)
				}
			case *templparser.TemplElementExpression:
				visitNodes(node.Children, false)
			}
		}
	}

	for _, top := range tf.Nodes {
		if ht, ok := top.(*templparser.HTMLTemplate); ok {
			visitNodes(ht.Children, false)
		}
	}

	formatted, violations := applyInsertions(filename, src, lineOffsets, insertLines)

	return formatted, violations, nil
}

func templNodeRange(src []byte, n templparser.Node) (templparser.Range, bool) {
	switch node := n.(type) {
	case *templparser.Element:
		return node.Range, true
	case *templparser.RawElement:
		return node.Range, true
	case *templparser.ScriptElement:
		return node.Range, true
	case *templparser.IfExpression:
		return node.Range, true
	case *templparser.ForExpression:
		return node.Range, true
	case *templparser.SwitchExpression:
		return node.Range, true
	case *templparser.TemplElementExpression:
		return node.Range, true
	case *templparser.CallTemplateExpression:
		return node.Range, true
	case *templparser.DocType:
		return node.Range, true
	case *templparser.Text:
		return node.Range, true
	case *templparser.StringExpression:
		return expandDelimitedRange(src, node.Expression.Range, 1), true
	case *templparser.GoCode:
		return expandDelimitedRange(src, node.Expression.Range, 2), true
	default:
		return templparser.Range{}, false
	}
}

func expandDelimitedRange(src []byte, r templparser.Range, braces int) templparser.Range {
	from := int(r.From.Index)
	opened := 0
	for from > 0 && opened < braces {
		from--
		if src[from] == '{' {
			opened++
		} else if src[from] != ' ' && src[from] != '\t' && src[from] != '\n' && src[from] != '\r' {
			break
		}
	}

	to := int(r.To.Index)
	closed := 0
	for to < len(src) && closed < braces {
		if src[to] == '}' {
			closed++
			to++
		} else if src[to] == ' ' || src[to] == '\t' || src[to] == '\n' || src[to] == '\r' {
			to++
		} else {
			break
		}
	}

	r.From.Index = int64(from)
	r.To.Index = int64(to)

	return r
}

func classifyTemplNode(n templparser.Node) templNodeKind {
	switch node := n.(type) {
	case *templparser.IfExpression, *templparser.ForExpression, *templparser.SwitchExpression:
		return templControlBlock
	case *templparser.Element:
		switch strings.ToLower(node.Name) {
		case "h1", "h2", "h3", "h4", "h5", "h6":
			return templHeading
		case "form", "section", "header", "nav", "main", "aside", "footer", "table":
			return templLandmark
		case "label":
			return templLabel
		case "input", "select", "textarea", "button":
			return templControl
		}
	}

	return templOther
}

func templTransitionReason(prev, next templNodeKind) string {
	if prev == templLabel && next == templControl {
		return ""
	}

	if prev == templHeading {
		return "after heading element"
	}

	if prev == templLandmark || next == templLandmark {
		return "around form or landmark region"
	}

	if prev == templControlBlock {
		return "after conditional or loop markup block"
	}

	return ""
}

func rangeEndLine(src []byte, lineOffsets []int, r templparser.Range) int {
	end := int(r.To.Index)
	if end > len(src) {
		end = len(src)
	}

	for end > int(r.From.Index) && (src[end-1] == ' ' || src[end-1] == '\t' || src[end-1] == '\n' || src[end-1] == '\r') {
		end--
	}

	if end > int(r.From.Index) {
		end--
	}

	return byteOffsetLine(lineOffsets, end)
}

func byteOffsetLine(lineOffsets []int, offset int) int {
	if offset < 0 || len(lineOffsets) == 0 {
		return 0
	}

	idx := sort.Search(len(lineOffsets), func(i int) bool {
		return lineOffsets[i] > offset
	})

	return idx
}

func applyInsertions(filename string, src []byte, lineOffsets []int, insertLines map[int]string) ([]byte, []Violation) {
	if len(insertLines) == 0 {
		return src, nil
	}

	lines := make([]int, 0, len(insertLines))
	for line := range insertLines {
		lines = append(lines, line)
	}

	sort.Ints(lines)

	violations := make([]Violation, 0, len(lines))
	offsets := make([]int, 0, len(lines))
	for _, line := range lines {
		violations = append(violations, Violation{
			File:   filename,
			Line:   line,
			Reason: insertLines[line],
		})
		if line >= 1 && line <= len(lineOffsets) {
			offsets = append(offsets, lineOffsets[line-1])
		}
	}

	return insertBlankLinesAtOffsets(src, offsets), violations
}

func computeLineOffsets(src []byte) []int {
	offsets := []int{0}
	for i, b := range src {
		if b == '\n' {
			offsets = append(offsets, i+1)
		}
	}

	return offsets
}

func insertBlankLinesAtOffsets(src []byte, offsets []int) []byte {
	if len(offsets) == 0 {
		return src
	}

	sort.Ints(offsets)

	var out bytes.Buffer
	out.Grow(len(src) + len(offsets))

	prev := 0
	for _, off := range offsets {
		if off < prev || off > len(src) {
			continue
		}

		out.Write(src[prev:off])
		out.WriteByte('\n')
		prev = off
	}

	out.Write(src[prev:])

	return out.Bytes()
}
