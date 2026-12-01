package main

import (
	"strings"
	"testing"
)

func TestFormatGoSource_InsertsBlankLineAfterControlBlock(t *testing.T) {
	input := `package sample

func handle(ok bool) string {
	if !ok {
		return "bad"
	}
	// Success path
	return "good"
}
`

	got, violations, err := formatGoSource("sample.go", []byte(input))
	if err != nil {
		t.Fatalf("formatGoSource: %v", err)
	}

	if len(violations) != 1 || violations[0].Line != 7 {
		t.Fatalf("unexpected violations: %+v", violations)
	}

	want := `package sample

func handle(ok bool) string {
	if !ok {
		return "bad"
	}

	// Success path
	return "good"
}
`
	if string(got) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", string(got), want)
	}

	// Idempotent on second pass.
	again, secondViolations, err := formatGoSource("sample.go", got)
	if err != nil {
		t.Fatalf("second pass: %v", err)
	}

	if len(secondViolations) != 0 || string(again) != want {
		t.Fatalf("expected idempotent result, got %d violations", len(secondViolations))
	}
}

func TestFormatGoSource_ChecksSelectCommClauseBodies(t *testing.T) {
	input := `package sample

func drain(ch chan int) int {
	select {
	case v, ok := <-ch:
		if !ok {
			return 0
		}
		if v < 0 {
			return -1
		}
		return v
	default:
		for i := 0; i < 2; i++ {
			ch <- i
		}
		return 1
	}
}
`

	got, violations, err := formatGoSource("sample.go", []byte(input))
	if err != nil {
		t.Fatalf("formatGoSource: %v", err)
	}

	if len(violations) != 3 {
		t.Fatalf("expected 3 violations in select clauses, got %+v", violations)
	}

	want := `package sample

func drain(ch chan int) int {
	select {
	case v, ok := <-ch:
		if !ok {
			return 0
		}

		if v < 0 {
			return -1
		}

		return v
	default:
		for i := 0; i < 2; i++ {
			ch <- i
		}

		return 1
	}
}
`
	if string(got) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", string(got), want)
	}
}

func TestFormatGoSource_PreservesNearbyGroupsAndLiterals(t *testing.T) {
	input := "package sample\n\nfunc keep() string {\n\ta := 1\n\tb := 2\n\tif a == b {\n\t\treturn `if true {\n\t\treturn\n\t}\n\tnext()`\n\t}\n\n\t// Discretionary gap preserved.\n\n\treturn \"ok\"\n}\n"

	got, violations, err := formatGoSource("sample.go", []byte(input))
	if err != nil {
		t.Fatalf("formatGoSource: %v", err)
	}

	if len(violations) != 0 {
		t.Fatalf("expected no violations, got %+v", violations)
	}

	if string(got) != input {
		t.Fatalf("unexpected modification:\n%s", string(got))
	}
}

func TestFormatTemplSource_SeparatesRegionsAndKeepsLabelWithControl(t *testing.T) {
	input := `package ui

templ Sample(ready bool) {
	<body>
		<h1>Title</h1>
		<form>
			<label for="url">URL</label>
			<input id="url" type="url"/>
		</form>
		<div id="status"></div>
		if ready {
			<span>Ready</span>
		}
		if !ready {
			<span>Waiting</span>
		}
	</body>
}
`

	got, violations, err := formatTemplSource("sample.templ", []byte(input))
	if err != nil {
		t.Fatalf("formatTemplSource: %v", err)
	}

	if len(violations) != 3 {
		t.Fatalf("expected 3 violations, got %+v", violations)
	}

	text := string(got)
	if !strings.Contains(text, "<label for=\"url\">URL</label>\n\t\t\t<input id=\"url\" type=\"url\"/>") {
		t.Fatalf("expected label and input to stay together:\n%s", text)
	}

	if !strings.Contains(text, "<h1>Title</h1>\n\n\t\t<form>") {
		t.Fatalf("expected blank line between heading and form:\n%s", text)
	}

	if !strings.Contains(text, "</form>\n\n\t\t<div id=\"status\"></div>") {
		t.Fatalf("expected blank line after form:\n%s", text)
	}

	if !strings.Contains(text, "\t\t}\n\n\t\tif !ready {") {
		t.Fatalf("expected blank line between conditional markup blocks:\n%s", text)
	}
}

func TestFormatGoSource_IgnoresLineDirectivesForPhysicalLines(t *testing.T) {
	input := "package sample\n\nfunc generatedLineDirective(ok bool) string {\n//line virtual.go:3\n\tif !ok {\n\t\treturn `line one\nline two`\n\t}\n\treturn \"ok\"\n}\n"

	got, violations, err := formatGoSource("sample.go", []byte(input))
	if err != nil {
		t.Fatalf("formatGoSource: %v", err)
	}

	if len(violations) != 1 || violations[0].Line != 9 {
		t.Fatalf("expected 1 violation at physical line 9, got %+v", violations)
	}

	want := "package sample\n\nfunc generatedLineDirective(ok bool) string {\n//line virtual.go:3\n\tif !ok {\n\t\treturn `line one\nline two`\n\t}\n\n\treturn \"ok\"\n}\n"
	if string(got) != want {
		t.Fatalf("got:\n%q\nwant:\n%q", string(got), want)
	}

	again, secondViolations, err := formatGoSource("sample.go", got)
	if err != nil {
		t.Fatalf("second pass: %v", err)
	}

	if len(secondViolations) != 0 || string(again) != want {
		t.Fatalf("expected idempotent result, got %d violations", len(secondViolations))
	}
}

func TestFormatGoSource_SkipsInlineMultilineBlockCommentSharingNextStatementLine(t *testing.T) {
	input := "package sample\n\nfunc inlineComment(ok bool) string {\n\tif !ok {\n\t\treturn \"bad\"\n\t} /* trailing\n\tcomment */ return \"ok\"\n}\n"

	got, violations, err := formatGoSource("sample.go", []byte(input))
	if err != nil {
		t.Fatalf("formatGoSource: %v", err)
	}

	if len(violations) != 0 {
		t.Fatalf("expected no insertion inside inline multiline block comment, got %+v", violations)
	}

	if string(got) != input {
		t.Fatalf("inline multiline block comment was modified:\ngot:\n%q\nwant:\n%q", string(got), input)
	}
}

func TestFormatTemplSource_SeparatesMultilineStringExpressionBeforeForm(t *testing.T) {
	input := `package ui

templ WithExpr(label string) {
	<div>
		{
			label
		}
		<form>
			<input type="text"/>
		</form>
	</div>
}
`

	got, violations, err := formatTemplSource("expr.templ", []byte(input))
	if err != nil {
		t.Fatalf("formatTemplSource: %v", err)
	}

	if len(violations) != 1 {
		t.Fatalf("expected 1 violation after multiline string expression closing brace, got %+v", violations)
	}

	if !strings.Contains(string(got), "\t\t}\n\n\t\t<form>") {
		t.Fatalf("expected blank line between closing } and <form>:\n%s", string(got))
	}

	again, secondViolations, err := formatTemplSource("expr.templ", got)
	if err != nil {
		t.Fatalf("second pass: %v", err)
	}

	if len(secondViolations) != 0 || string(again) != string(got) {
		t.Fatalf("expected idempotent result, got %d violations", len(secondViolations))
	}
}

func TestFormatTemplSource_PreservesRawStringLiteralsByteForByte(t *testing.T) {
	rawLiteral := "`<h1>Literal Heading</h1>\n<form>Not markup</form>`"
	input := "package ui\n\ntempl WithRawString() {\n\t<div>\n\t\t{ " + rawLiteral + " }\n\t</div>\n}\n"

	got, violations, err := formatTemplSource("raw.templ", []byte(input))
	if err != nil {
		t.Fatalf("formatTemplSource: %v", err)
	}

	if len(violations) != 0 {
		t.Fatalf("expected no violations for raw Go string literal, got %+v", violations)
	}

	if string(got) != input {
		t.Fatalf("raw string literal was altered:\ngot:\n%q\nwant:\n%q", string(got), input)
	}
}
