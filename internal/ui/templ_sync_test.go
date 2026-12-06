package ui

import (
	"bytes"
	"go/format"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/a-h/templ"
	"github.com/a-h/templ/generator"
	"github.com/a-h/templ/parser/v2"
)

func TestTemplGeneratedFilesUpToDate(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}

	uiDir := filepath.Join(repoRoot, "internal", "ui")
	matches, err := filepath.Glob(filepath.Join(uiDir, "*.templ"))
	if err != nil {
		t.Fatalf("glob templ files: %v", err)
	}

	if len(matches) == 0 {
		t.Fatalf("expected at least one .templ file in %s", uiDir)
	}

	for _, templPath := range matches {
		tf, err := parser.Parse(templPath)
		if err != nil {
			t.Fatalf("parse %s: %v", templPath, err)
		}

		relPath, err := filepath.Rel(repoRoot, templPath)
		if err != nil {
			t.Fatalf("rel path for %s: %v", templPath, err)
		}

		var buf bytes.Buffer
		_, err = generator.Generate(
			tf,
			&buf,
			generator.WithVersion(templ.Version()),
			generator.WithFileName(filepath.ToSlash(relPath)),
		)
		if err != nil {
			t.Fatalf("generate %s: %v", templPath, err)
		}

		want, err := format.Source(buf.Bytes())
		if err != nil {
			t.Fatalf("format generated %s: %v", templPath, err)
		}

		genPath := strings.TrimSuffix(templPath, ".templ") + "_templ.go"
		got, err := os.ReadFile(genPath)
		if err != nil {
			t.Fatalf("read committed %s: %v (run 'make generate' to regenerate)", genPath, err)
		}

		if !bytes.Equal(got, want) {
			t.Errorf("%s is out of date with %s; run 'make generate' to regenerate", filepath.Base(genPath), filepath.Base(templPath))
		}
	}
}

func TestTemplatesHaveNoConsoleLog(t *testing.T) {
	matches, err := filepath.Glob("*.templ")
	if err != nil {
		t.Fatalf("glob templ files: %v", err)
	}

	for _, templPath := range matches {
		raw, err := os.ReadFile(templPath)
		if err != nil {
			t.Fatalf("read %s: %v", templPath, err)
		}

		for i, line := range strings.Split(string(raw), "\n") {
			if strings.Contains(line, "console.log(") {
				t.Errorf("%s:%d: remove leftover console.log(...) debug output from template", templPath, i+1)
			}
		}
	}
}
