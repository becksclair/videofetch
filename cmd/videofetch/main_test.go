package main

import (
	"bytes"
	"encoding/json"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

func TestEntrypoint_DownloadSingle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stub for yt-dlp assumes POSIX environment")
	}

	tmpDir := t.TempDir()
	binDir := filepath.Join(tmpDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir binDir: %v", err)
	}

	stubPath := filepath.Join(binDir, "yt-dlp")
	stubScript := "#!/bin/sh\nif [ \"$1\" = \"--help\" ]; then echo \"--progress-template\"; exit 0; fi\nif [ \"$1\" = \"--version\" ]; then echo \"2026.01.01\"; exit 0; fi\nexit 0\n"
	if err := os.WriteFile(stubPath, []byte(stubScript), 0o755); err != nil {
		t.Fatalf("write fake yt-dlp: %v", err)
	}

	binaryPath := filepath.Join(tmpDir, "videofetch")
	buildCmd := exec.Command("go", "build", "-o", binaryPath, ".")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build videofetch binary: %v\n%s", err, string(out))
	}

	port := reserveFreePort(t)
	dbPath := filepath.Join(tmpDir, "videofetch.db")
	outDir := filepath.Join(tmpDir, "downloads")

	cmd := exec.Command(
		binaryPath,
		"--host", "127.0.0.1",
		"--port", port,
		"--db", dbPath,
		"--output-dir", outDir,
		"--workers", "1",
		"--log-level", "error",
	)
	cmd.Env = append(os.Environ(), "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	var output syncBuffer
	cmd.Stdout = &output
	cmd.Stderr = &output

	if err := cmd.Start(); err != nil {
		t.Fatalf("start videofetch: %v", err)
	}

	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Signal(os.Interrupt)
		}

		done := make(chan error, 1)
		go func() {
			done <- cmd.Wait()
		}()

		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	})

	baseURL := "http://127.0.0.1:" + port
	waitForHealthz(t, baseURL, &output)

	// Success case: enqueue a valid URL.
	respBody, status := postJSON(t, baseURL+"/api/download_single", map[string]string{"url": "https://example.com/video"})
	if status != http.StatusOK {
		t.Fatalf("expected 200 for valid URL, got %d: %s", status, respBody)
	}

	var okResp struct {
		Status  string `json:"status"`
		Message string `json:"message"`
		DBID    int64  `json:"db_id"`
	}
	if err := json.Unmarshal(respBody, &okResp); err != nil {
		t.Fatalf("decode success response: %v", err)
	}

	if okResp.Status != "success" || okResp.Message != "enqueued" || okResp.DBID <= 0 {
		t.Fatalf("unexpected success payload: %+v", okResp)
	}

	// Failure case: reject an invalid URL with stable client-facing error code.
	errBody, errStatus := postJSON(t, baseURL+"/api/download_single", map[string]string{"url": "not-a-valid-url"})
	if errStatus != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid URL, got %d: %s", errStatus, errBody)
	}

	var errResp struct {
		Status  string `json:"status"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(errBody, &errResp); err != nil {
		t.Fatalf("decode error response: %v", err)
	}

	if errResp.Status != "error" || errResp.Message != "invalid_url" {
		t.Fatalf("unexpected error payload: %+v", errResp)
	}
}

func TestPackageDependencyBoundaries(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}

	forbidden := map[string][]string{
		"internal/config":   {"videofetch/internal/server", "videofetch/internal/store", "videofetch/internal/download", "videofetch/internal/ui"},
		"internal/logging":  {"videofetch/internal/server", "videofetch/internal/store", "videofetch/internal/download", "videofetch/internal/ui"},
		"internal/store":    {"videofetch/internal/server", "videofetch/internal/download", "videofetch/internal/ui"},
		"internal/download": {"videofetch/internal/server", "videofetch/internal/ui"},
		"internal/ui":       {"videofetch/internal/server", "videofetch/internal/store"},
	}

	fset := token.NewFileSet()
	for pkgDir, disallowedImports := range forbidden {
		absDir := filepath.Join(repoRoot, pkgDir)
		err := filepath.WalkDir(absDir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}

			if d.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
				return nil
			}

			file, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if parseErr != nil {
				return parseErr
			}

			for _, imp := range file.Imports {
				impPath := strings.Trim(imp.Path.Value, "\"")
				for _, banned := range disallowedImports {
					if impPath == banned {
						rel, _ := filepath.Rel(repoRoot, path)
						t.Errorf("dependency boundary violation: %s imports %q (not allowed from %s)", rel, impPath, pkgDir)
					}
				}
			}

			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", pkgDir, err)
		}
	}
}

func reserveFreePort(t *testing.T) string {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve free port: %v", err)
	}

	defer ln.Close()

	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("split host port: %v", err)
	}

	return port
}

func waitForHealthz(t *testing.T, baseURL string, output *syncBuffer) {
	t.Helper()

	client := &http.Client{Timeout: 500 * time.Millisecond}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(baseURL + "/healthz")
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && strings.TrimSpace(string(body)) == "ok" {
				return
			}
		}

		time.Sleep(50 * time.Millisecond)
	}

	t.Fatalf("server did not become healthy at %s/healthz; output=%s", baseURL, output.String())
}

func postJSON(t *testing.T, url string, payload any) ([]byte, int) {
	t.Helper()

	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Post(url, "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}

	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}

	return body, resp.StatusCode
}
