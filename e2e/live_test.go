package e2e_test

import (
	"os"
	"strings"
	"testing"
)

// Live tests use the real network and are opt-in because search engines and
// external sites can be unavailable or rate-limited.
func requireLive(t *testing.T) string {
	t.Helper()
	if os.Getenv("PANDAXNG_E2E_LIVE") != "1" {
		t.Skip("set PANDAXNG_E2E_LIVE=1 to run live network tests")
	}
	return requireLightpanda(t)
}

func TestLiveFetch(t *testing.T) {
	lightpanda := requireLive(t)

	t.Run("markdown", func(t *testing.T) {
		result := runCLI(t, nil, "fetch", "https://example.com", "--lightpanda", lightpanda, "--timeout", "20s")
		if result.exitCode != 0 {
			t.Fatalf("live fetch failed: code=%d\nstderr:\n%s", result.exitCode, result.stderr)
		}
		if strings.TrimSpace(result.stdout) == "" || !strings.Contains(result.stdout, "iana.org") {
			t.Fatalf("unexpected Markdown from example.com:\n%s", result.stdout)
		}
	})

	t.Run("html", func(t *testing.T) {
		result := runCLI(t, nil, "fetch", "https://example.com", "--lightpanda", lightpanda, "--timeout", "20s", "--format", "html")
		if result.exitCode != 0 {
			t.Fatalf("live fetch html failed: code=%d\nstderr:\n%s", result.exitCode, result.stderr)
		}
		lower := strings.ToLower(result.stdout)
		if !strings.Contains(lower, "<html") || !strings.Contains(lower, "<title>example domain</title>") {
			t.Fatalf("unexpected HTML from example.com:\n%s", result.stdout)
		}
	})
}

func TestLiveSearch(t *testing.T) {
	lightpanda := requireLive(t)
	result := runCLI(t, nil, "search", "lightpanda browser",
		"--limit", "3", "--timeout", "20s", "--lightpanda", lightpanda)
	if result.exitCode != 0 {
		t.Fatalf("live search failed: code=%d\nstdout:\n%s\nstderr:\n%s", result.exitCode, result.stdout, result.stderr)
	}
	report := parseSearchReport(t, result.stdout)
	if len(report) != 4 {
		t.Fatalf("expected all four engine groups, got %d: %s", len(report), result.stdout)
	}
	successful := 0
	for _, engine := range []string{"duckduckgo", "brave", "yahoo", "bing"} {
		group, ok := report[engine]
		if !ok || group.Status == "" || group.Elapsed <= 0 {
			t.Fatalf("missing report metadata for %s: %+v", engine, group)
		}
		if group.Status == "ok" && len(group.Results) > 0 {
			successful++
			for _, row := range group.Results {
				if !strings.HasPrefix(row.URL, "http://") && !strings.HasPrefix(row.URL, "https://") {
					t.Fatalf("%s returned invalid URL %q", engine, row.URL)
				}
				if strings.TrimSpace(row.Title) == "" {
					t.Fatalf("%s returned result without title: %+v", engine, row)
				}
			}
		}
	}
	if successful == 0 {
		t.Fatalf("no engine returned live results: %s", result.stdout)
	}
}
