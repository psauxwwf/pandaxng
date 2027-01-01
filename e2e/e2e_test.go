package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
)

var binaryPath string

func TestMain(m *testing.M) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		fmt.Fprintln(os.Stderr, "cannot determine e2e test directory")
		os.Exit(1)
	}
	root := filepath.Dir(filepath.Dir(file))
	tmpBase := "/tmp/opencode"
	if _, err := os.Stat(tmpBase); err != nil {
		tmpBase = ""
	}
	dir, err := os.MkdirTemp(tmpBase, "pandaxng-e2e-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	binaryPath = filepath.Join(dir, "pandaxng")
	build := exec.Command("go", "build", "-o", binaryPath, "./cmd/pandaxng")
	build.Dir = root
	if output, err := build.CombinedOutput(); err != nil {
		os.RemoveAll(dir)
		fmt.Fprintf(os.Stderr, "build pandaxng: %v\n%s", err, output)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type cliResult struct {
	stdout   string
	stderr   string
	exitCode int
}

type capturedOutput struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	firstLine chan string
}

func (c *capturedOutput) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, err := c.buf.Write(p)
	if c.firstLine != nil {
		if end := bytes.IndexByte(c.buf.Bytes(), '\n'); end >= 0 {
			c.firstLine <- string(c.buf.Bytes()[:end+1])
			c.firstLine = nil
		}
	}
	return n, err
}

func (c *capturedOutput) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

func runCLI(t *testing.T, env []string, args ...string) cliResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binaryPath, args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("pandaxng %v timed out: %v\nstderr:\n%s", args, ctx.Err(), stderr.String())
	}
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("run pandaxng %v: %v", args, err)
		}
		exitCode = exitErr.ExitCode()
	}
	return cliResult{stdout: stdout.String(), stderr: stderr.String(), exitCode: exitCode}
}

func newFixtureServer(t *testing.T) *httptest.Server {
	t.Helper()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/api":
			time.Sleep(200 * time.Millisecond)
			fmt.Fprint(w, "JavaScript executed")
		case "/page":
			fmt.Fprint(w, `<!doctype html><html><head><title>E2E Fixture</title></head><body>
<h1>Привет</h1><p id="dynamic">before</p><a href="https://example.com">Link</a>
<script>
fetch('/api').then(r => r.text()).then(text => {
  setTimeout(() => document.getElementById('dynamic').textContent = text, 200);
});
</script>
</body></html>`)
		case "/404":
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `<!doctype html><html><body><h1>Error page 404</h1></body></html>`)
		case "/bing":
			if r.URL.Query().Get("q") == "blocked" {
				fmt.Fprint(w, `<!doctype html><html><head><title>Bing blocked</title></head><body>`+
					`<div id="b_captcha"></div><ol id="b_results">`+
					`<li class="b_algo"><h2><a href="https://example.com/">Ignored on challenge</a></h2></li>`+
					`</ol></body></html>`)
				return
			}
			fmt.Fprint(w, `<!doctype html><html><head><title>Bing E2E</title></head><body>
<ol id="b_results">
<li class="b_ad"><h2><a href="https://ads.example/">Advertisement</a></h2></li>
<li class="b_algo"><h2><a href="https://example.com/">Example E2E</a></h2><div class="b_caption"><p>Bing snippet</p></div></li>
<li class="b_algo"><h2><a href="https://example.com/">Duplicate</a></h2></li>
<li class="b_algo"><h2><a href="https://second.example/">Second E2E</a></h2><div class="b_snippet">Second snippet</div></li>
</ol>
</body></html>`)
		case "/ddg":
			fmt.Fprint(w, `<!doctype html><html><head><title>DuckDuckGo E2E</title></head><body>
<div class="results">
<div class="result"><h2 class="result__title"><a class="result__a" href="https://example.com/">Duck E2E</a></h2><a class="result__snippet">Duck snippet</a></div>
<div class="result"><h2 class="result__title"><a class="result__a" href="https://example.org/second">Second duck</a></h2><a class="result__snippet">Second duck snippet</a></div>
</div>
</body></html>`)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, "<!doctype html><html><body>Not found</body></html>")
		}
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func requireLightpanda(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("lightpanda")
	if err != nil {
		t.Skip("Lightpanda is not installed")
	}
	return path
}

// searchWrapper rewrites the built-in search engine URLs in the PandaScript
// input to local fixtures, so the real CLI, embedded parsers, and Lightpanda
// can run without external network access.
func searchWrapper(t *testing.T, fixtureURL string) (string, []string) {
	t.Helper()
	realBinary := requireLightpanda(t)
	path := filepath.Join(t.TempDir(), "lightpanda")
	script := `#!/bin/sh
set -eu
real="$E2E_PANDAXNG_LIGHTPANDA"
base="$E2E_PANDAXNG_FIXTURE"
sed \
  -e "s#https://html.duckduckgo.com/html/?#$base/ddg?#g" \
  -e "s#https://search.brave.com/search?#$base/brave?#g" \
  -e "s#https://search.yahoo.com/search?#$base/yahoo?#g" \
  -e "s#https://www.bing.com/search?#$base/bing?#g" \
  | "$real" "$@"
`
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"E2E_PANDAXNG_LIGHTPANDA=" + realBinary,
		"E2E_PANDAXNG_FIXTURE=" + fixtureURL,
	}
	return path, env
}

func TestCLIBasics(t *testing.T) {
	result := runCLI(t, nil, "--help")
	if result.exitCode != 0 || !strings.Contains(result.stdout, "search") ||
		!strings.Contains(result.stdout, "fetch") || !strings.Contains(result.stdout, "mcp") {
		t.Fatalf("unexpected help: code=%d\nstdout:\n%s\nstderr:\n%s", result.exitCode, result.stdout, result.stderr)
	}

	for _, tc := range []struct {
		command, want string
	}{
		{"fetch", "(10s)"},
		{"mcp", "defaults: search 20s, fetch 10s"},
	} {
		result = runCLI(t, nil, tc.command, "--help")
		if result.exitCode != 0 || !strings.Contains(result.stdout, tc.want) {
			t.Fatalf("%s help: code=%d stdout=%q stderr=%q", tc.command, result.exitCode, result.stdout, result.stderr)
		}
	}

	result = runCLI(t, nil, "--version")
	if result.exitCode != 0 || !strings.Contains(result.stdout, "pandaxng version") {
		t.Fatalf("unexpected version output: code=%d stdout=%q stderr=%q", result.exitCode, result.stdout, result.stderr)
	}

	result = runCLI(t, nil, "search", "--list-engines")
	if result.exitCode != 0 || result.stdout != "duckduckgo\nbrave\nyahoo\nbing\n" {
		t.Fatalf("unexpected engines: code=%d stdout=%q stderr=%q", result.exitCode, result.stdout, result.stderr)
	}

	for _, tc := range []struct {
		name string
		args []string
	}{
		{"missing query", []string{"search"}},
		{"invalid engine", []string{"search", "test", "--engines", "google"}},
		{"invalid wait mode", []string{"search", "test", "--wait-until", "invalid"}},
		{"invalid timeout", []string{"search", "test", "--timeout", "0s"}},
		{"invalid fetch URL", []string{"fetch", "file:///etc/passwd"}},
		{"invalid fetch format", []string{"fetch", "https://example.com", "--format", "pdf"}},
		{"invalid MCP transport", []string{"mcp", "--transport", "sse"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := runCLI(t, nil, tc.args...)
			if result.exitCode == 0 || strings.TrimSpace(result.stderr) == "" {
				t.Fatalf("expected failure: code=%d stdout=%q stderr=%q", result.exitCode, result.stdout, result.stderr)
			}
		})
	}
}

func TestFetchCLI(t *testing.T) {
	lightpanda := requireLightpanda(t)
	fixture := newFixtureServer(t)
	pageURL := fixture.URL + "/page"

	t.Run("markdown default", func(t *testing.T) {
		result := runCLI(t, nil, "fetch", pageURL, "--lightpanda", lightpanda)
		if result.exitCode != 0 {
			t.Fatalf("fetch failed: code=%d\nstderr:\n%s", result.exitCode, result.stderr)
		}
		for _, want := range []string{"# Привет", "[Link](https://example.com"} {
			if !strings.Contains(result.stdout, want) {
				t.Fatalf("missing %q in Markdown output:\n%s", want, result.stdout)
			}
		}
	})

	t.Run("markdown JavaScript", func(t *testing.T) {
		result := runCLI(t, nil, "fetch", pageURL, "--lightpanda", lightpanda, "--timeout", "10s", "--wait-until", "done")
		if result.exitCode != 0 {
			t.Fatalf("fetch failed: code=%d\nstderr:\n%s", result.exitCode, result.stderr)
		}
		for _, want := range []string{"# Привет", "JavaScript executed", "[Link](https://example.com"} {
			if !strings.Contains(result.stdout, want) {
				t.Fatalf("missing %q in Markdown output:\n%s", want, result.stdout)
			}
		}
		if strings.Contains(result.stdout, "before") {
			t.Fatalf("JavaScript did not update page before Markdown dump:\n%s", result.stdout)
		}
	})

	t.Run("html", func(t *testing.T) {
		result := runCLI(t, nil, "fetch", pageURL, "--lightpanda", lightpanda, "--timeout", "10s", "--format", "html", "--wait-until", "done")
		if result.exitCode != 0 {
			t.Fatalf("fetch html failed: code=%d\nstderr:\n%s", result.exitCode, result.stderr)
		}
		for _, want := range []string{"<h1>Привет</h1>", "JavaScript executed"} {
			if !strings.Contains(result.stdout, want) {
				t.Fatalf("missing %q in HTML output:\n%s", want, result.stdout)
			}
		}
	})

	t.Run("semantic tree", func(t *testing.T) {
		result := runCLI(t, nil, "fetch", pageURL, "--lightpanda", lightpanda, "--timeout", "10s", "--format", "semantic_tree_text", "--wait-until", "done")
		if result.exitCode != 0 {
			t.Fatalf("fetch semantic tree failed: code=%d\nstderr:\n%s", result.exitCode, result.stderr)
		}
		for _, want := range []string{"heading 'Привет'", "JavaScript executed"} {
			if !strings.Contains(result.stdout, want) {
				t.Fatalf("missing %q in semantic tree output:\n%s", want, result.stdout)
			}
		}
	})

	t.Run("HTTP error page is content", func(t *testing.T) {
		result := runCLI(t, nil, "fetch", fixture.URL+"/404", "--lightpanda", lightpanda, "--timeout", "10s", "--wait-until", "domcontentloaded")
		if result.exitCode != 0 {
			t.Fatalf("HTTP 404 should succeed: code=%d\nstderr:\n%s", result.exitCode, result.stderr)
		}
		if !strings.Contains(result.stdout, "Error page 404") {
			t.Fatalf("missing error page content:\n%s", result.stdout)
		}
	})
}

type searchReport map[string]struct {
	Status  string `json:"status"`
	Results []struct {
		URL     string `json:"url"`
		Title   string `json:"title"`
		Content string `json:"content"`
	} `json:"results"`
	Error   string  `json:"error"`
	Elapsed float64 `json:"elapsed"`
}

func parseSearchReport(t *testing.T, raw string) searchReport {
	t.Helper()
	var report searchReport
	if err := json.Unmarshal([]byte(raw), &report); err != nil {
		t.Fatalf("invalid JSON report: %v\n%s", err, raw)
	}
	return report
}

func TestSearchCLI(t *testing.T) {
	fixture := newFixtureServer(t)
	wrapper, env := searchWrapper(t, fixture.URL)

	t.Run("grouped results from multiple engines", func(t *testing.T) {
		result := runCLI(t, env, "search", "test query", "--engines", "bing,duckduckgo",
			"--limit", "2", "--timeout", "10s", "--lightpanda", wrapper)
		if result.exitCode != 0 {
			t.Fatalf("search failed: code=%d\nstdout:\n%s\nstderr:\n%s", result.exitCode, result.stdout, result.stderr)
		}
		report := parseSearchReport(t, result.stdout)
		if len(report) != 2 {
			t.Fatalf("expected two engine groups, got %d: %s", len(report), result.stdout)
		}
		bing, ok := report["bing"]
		if !ok || bing.Status != "ok" || len(bing.Results) != 2 || bing.Error != "" || bing.Elapsed <= 0 {
			t.Fatalf("unexpected bing report: %+v", bing)
		}
		if bing.Results[0].URL != "https://example.com/" || bing.Results[0].Title != "Example E2E" || bing.Results[0].Content != "Bing snippet" {
			t.Fatalf("unexpected first bing result: %+v", bing.Results[0])
		}
		if bing.Results[1].URL != "https://second.example/" || bing.Results[1].Content != "Second snippet" {
			t.Fatalf("unexpected second bing result: %+v", bing.Results[1])
		}
		ddg, ok := report["duckduckgo"]
		if !ok || ddg.Status != "ok" || len(ddg.Results) != 2 {
			t.Fatalf("unexpected duckduckgo report: %+v", ddg)
		}
		if ddg.Results[0].URL != "https://example.com/" || ddg.Results[0].Title != "Duck E2E" || ddg.Results[0].Content != "Duck snippet" {
			t.Fatalf("unexpected duckduckgo result: %+v", ddg.Results[0])
		}
	})

	t.Run("partial failure keeps successful engine and exits zero", func(t *testing.T) {
		result := runCLI(t, env, "search", "blocked", "--engines", "bing,duckduckgo",
			"--timeout", "10s", "--lightpanda", wrapper)
		if result.exitCode != 0 {
			t.Fatalf("partial failure should exit 0: code=%d\nstdout:\n%s\nstderr:\n%s", result.exitCode, result.stdout, result.stderr)
		}
		report := parseSearchReport(t, result.stdout)
		bing := report["bing"]
		if bing.Status != "blocked" || bing.Error == "" || bing.Results == nil || len(bing.Results) != 0 {
			t.Fatalf("unexpected blocked bing group: %+v", bing)
		}
		ddg := report["duckduckgo"]
		if ddg.Status != "ok" || len(ddg.Results) != 2 {
			t.Fatalf("unexpected duckduckgo group after partial failure: %+v", ddg)
		}
	})

	t.Run("all engines failed exits one with JSON report", func(t *testing.T) {
		result := runCLI(t, env, "search", "blocked", "--engines", "bing",
			"--timeout", "10s", "--lightpanda", wrapper)
		if result.exitCode != 1 {
			t.Fatalf("expected exit 1, got %d\nstdout:\n%s\nstderr:\n%s", result.exitCode, result.stdout, result.stderr)
		}
		report := parseSearchReport(t, result.stdout)
		if len(report) != 1 || report["bing"].Status != "blocked" || report["bing"].Error == "" {
			t.Fatalf("unexpected failed report: %s", result.stdout)
		}
		if strings.TrimSpace(result.stderr) == "" {
			t.Fatal("expected diagnostic on stderr")
		}
	})
}

func initializeMCP(t *testing.T, ctx context.Context, c *client.Client) {
	t.Helper()
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	var request mcp.InitializeRequest
	request.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	request.Params.ClientInfo = mcp.Implementation{Name: "pandaxng-e2e", Version: "1"}
	result, err := c.Initialize(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if result.ServerInfo.Name != "pandaxng" {
		t.Fatalf("unexpected server info: %+v", result.ServerInfo)
	}
}

func callMCPTool(t *testing.T, ctx context.Context, c *client.Client, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	var request mcp.CallToolRequest
	request.Params.Name = name
	request.Params.Arguments = args
	result, err := c.CallTool(ctx, request)
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	return result
}

func mcpText(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	if result.IsError {
		t.Fatalf("unexpected tool error: %+v", result.Content)
	}
	if len(result.Content) != 1 {
		t.Fatalf("unexpected tool content: %+v", result.Content)
	}
	text, ok := result.Content[0].(mcp.TextContent)
	if !ok {
		t.Fatalf("unexpected content type: %T", result.Content[0])
	}
	return text.Text
}

func listToolNames(t *testing.T, ctx context.Context, c *client.Client) []string {
	t.Helper()
	listed, err := c.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "fetch_content,search" {
		t.Fatalf("unexpected tools: %v", names)
	}
	return names
}

func verifyMCPFetch(t *testing.T, ctx context.Context, c *client.Client, fixtureURL, format, marker string) {
	t.Helper()
	args := map[string]any{"url": fixtureURL + "/page", "timeout": 10}
	if format != "" {
		args["format"] = format
	}
	text := mcpText(t, callMCPTool(t, ctx, c, "fetch_content", args))
	if !strings.Contains(text, marker) {
		t.Fatalf("missing %q in default MCP fetch result:\n%s", marker, text)
	}
	args["wait_until"] = "done"
	text = mcpText(t, callMCPTool(t, ctx, c, "fetch_content", args))
	for _, want := range []string{marker, "JavaScript executed"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in MCP fetch result:\n%s", want, text)
		}
	}
}

func verifyMCPSearch(t *testing.T, ctx context.Context, c *client.Client) {
	t.Helper()
	result := callMCPTool(t, ctx, c, "search", map[string]any{
		"query": "test", "engines": []string{"bing"}, "max_results": 1, "timeout": 10,
	})
	text := mcpText(t, result)
	report := parseSearchReport(t, text)
	bing, ok := report["bing"]
	if len(report) != 1 || !ok || bing.Status != "ok" || len(bing.Results) != 1 {
		t.Fatalf("unexpected MCP search report: %s", text)
	}
	if bing.Results[0].URL != "https://example.com/" || bing.Results[0].Title != "Example E2E" {
		t.Fatalf("unexpected MCP search result: %+v", bing.Results[0])
	}
	if result.StructuredContent == nil {
		t.Fatal("missing structuredContent for search result")
	}
}

func TestMCPStdio(t *testing.T) {
	fixture := newFixtureServer(t)
	wrapper, env := searchWrapper(t, fixture.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, binaryPath, "mcp", "--transport", "stdio",
		"--lightpanda", wrapper, "--timeout", "10s")
	cmd.Env = append(os.Environ(), env...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, childStdout, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	var stdoutLog, stderr capturedOutput
	cmd.Stdout, cmd.Stderr = childStdout, &stderr
	if err := cmd.Start(); err != nil {
		stdout.Close()
		childStdout.Close()
		t.Fatal(err)
	}
	childStdout.Close()
	clientStdout, forward := io.Pipe()
	drained := make(chan struct{})
	go func() {
		if _, err := io.Copy(io.MultiWriter(&stdoutLog, forward), stdout); err != nil {
			_, _ = io.Copy(&stdoutLog, stdout)
		}
		forward.Close()
		stdout.Close()
		close(drained)
	}()
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	exited := false
	drainComplete := false
	cleanup := func() {
		forward.Close()
		if !exited {
			_ = cmd.Process.Kill()
			<-waitCh
			exited = true
		}
		if !drainComplete {
			<-drained
			drainComplete = true
		}
	}
	defer func() {
		cleanup()
		if t.Failed() {
			t.Logf("stdio server stdout:\n%s\nstderr:\n%s", stdoutLog.String(), stderr.String())
		}
	}()

	c := client.NewClient(transport.NewIO(clientStdout, stdin, nil))
	defer c.Close()
	initializeMCP(t, ctx, c)
	listToolNames(t, ctx, c)

	verifyMCPFetch(t, ctx, c, fixture.URL, "", "# Привет")
	verifyMCPFetch(t, ctx, c, fixture.URL, "html", "<h1>Привет</h1>")
	verifyMCPSearch(t, ctx, c)

	errorResult := callMCPTool(t, ctx, c, "fetch_content", map[string]any{"url": "file:///etc/passwd"})
	if !errorResult.IsError {
		t.Fatalf("expected isError for invalid fetch URL: %+v", errorResult)
	}

	_ = stdin.Close()
	waitForExit, waitForDrain := waitCh, drained
	timer := time.NewTimer(6 * time.Second)
	defer timer.Stop()
	var exitErr error
	for waitForExit != nil || waitForDrain != nil {
		select {
		case exitErr = <-waitForExit:
			exited = true
			waitForExit = nil
		case <-waitForDrain:
			drainComplete = true
			waitForDrain = nil
		case <-timer.C:
			cleanup()
			t.Fatalf("stdio server did not stop at EOF\nstdout:\n%s\nstderr:\n%s", stdoutLog.String(), stderr.String())
		}
	}
	if exitErr != nil {
		t.Fatalf("stdio server exited with %v\nstdout:\n%s\nstderr:\n%s", exitErr, stdoutLog.String(), stderr.String())
	}
}

func TestMCPHTTP(t *testing.T) {
	fixture := newFixtureServer(t)
	wrapper, env := searchWrapper(t, fixture.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, binaryPath, "mcp", "--transport", "http",
		"--listen", "127.0.0.1:0", "--lightpanda", wrapper, "--timeout", "10s")
	cmd.Env = append(os.Environ(), env...)
	lineCh := make(chan string, 1)
	stderr := capturedOutput{firstLine: lineCh}
	var stdout capturedOutput
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	exited := false
	cleanup := func() {
		if !exited {
			_ = cmd.Process.Kill()
			<-waitCh
			exited = true
		}
	}
	defer func() {
		cleanup()
		if t.Failed() {
			t.Logf("HTTP server stdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
		}
	}()

	var endpoint string
	select {
	case line := <-lineCh:
		endpoint = strings.TrimSpace(strings.TrimPrefix(line, "MCP HTTP listening on http://"))
		endpoint = "http://" + endpoint
	case err := <-waitCh:
		exited = true
		t.Fatalf("HTTP server exited during startup: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	case <-ctx.Done():
		cleanup()
		t.Fatalf("HTTP server startup timed out\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
	}
	if !strings.HasPrefix(endpoint, "http://127.0.0.1:") || !strings.HasSuffix(endpoint, "/mcp") {
		t.Fatalf("unexpected MCP endpoint %q", endpoint)
	}

	c, err := client.NewStreamableHttpClient(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	initializeMCP(t, ctx, c)
	listToolNames(t, ctx, c)
	verifyMCPFetch(t, ctx, c, fixture.URL, "html", "<h1>Привет</h1>")
	verifyMCPSearch(t, ctx, c)
	c.Close()

	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-waitCh:
		exited = true
		if err != nil {
			t.Fatalf("HTTP server shutdown failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
		}
	case <-time.After(10 * time.Second):
		cleanup()
		t.Fatalf("HTTP server did not stop after interrupt\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
	}
}
