package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"pandaxng/internal/pandaxng"
)

func TestListEngines(t *testing.T) {
	cmd := rootCmd()
	var output bytes.Buffer
	cmd.SetOut(&output)
	cmd.SetArgs([]string{"search", "--list-engines"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if output.String() != "duckduckgo\nbrave\nyahoo\nbing\n" {
		t.Fatal(output.String())
	}
}

func TestHelp(t *testing.T) {
	cmd := rootCmd()
	var output bytes.Buffer
	cmd.SetOut(&output)
	cmd.SetArgs([]string{})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "search") || !strings.Contains(output.String(), "fetch") {
		t.Fatal(output.String())
	}
}

func TestSubcommandHelp(t *testing.T) {
	for _, name := range []string{"search", "fetch", "mcp"} {
		t.Run(name, func(t *testing.T) {
			cmd := rootCmd()
			var output bytes.Buffer
			cmd.SetOut(&output)
			cmd.SetArgs([]string{name, "--help"})
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(output.String(), "--wait-until") {
				t.Fatalf("missing --wait-until in %s help: %s", name, output.String())
			}
		})
	}
}

func TestUnknownFlag(t *testing.T) {
	for _, args := range [][]string{
		{"search", "test", "--unknown"},
		{"fetch", "https://example.com", "--unknown"},
		{"mcp", "--unknown"},
	} {
		cmd := rootCmd()
		cmd.SetArgs(args)
		if err := cmd.Execute(); err == nil {
			t.Fatalf("expected error for %v", args)
		}
	}
}

func TestContextCancellation(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "lightpanda")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nexec sleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := runFetch(ctx, "https://example.com", pandaxng.FetchOptions{Binary: binary, Timeout: time.Second}, io.Discard)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context cancellation, got %v", err)
	}
}

func TestSearchDefaultJobs(t *testing.T) {
	flag := searchCmd().Flags().Lookup("jobs")
	if flag == nil || flag.DefValue != "4" || !strings.Contains(flag.Usage, "1–4") {
		t.Fatalf("unexpected jobs flag: %+v", flag)
	}
}

func TestBingSearchCommand(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "lightpanda")
	script := `#!/bin/sh
input=$(cat)
case "$input" in *'"url":"https://www.bing.com/search?count=7'*'#b_results > .b_algo'*) ;; *) exit 9 ;; esac
printf '%s\n' '{"status":"ok","results":[{"url":"https://www.bing.com/ck/a?u=a1aHR0cHM6Ly9leGFtcGxlLmNvbS8","title":"Example","content":"Snippet"}]}'
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := rootCmd()
	var output bytes.Buffer
	cmd.SetOut(&output)
	cmd.SetArgs([]string{"search", "test", "--engines", "bing", "--limit", "7", "--lightpanda", binary})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var report map[string]struct {
		Status  string `json:"status"`
		Results []struct {
			URL string `json:"url"`
		} `json:"results"`
	}
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if len(report) != 1 || len(report["bing"].Results) != 1 || report["bing"].Results[0].URL != "https://example.com/" {
		t.Fatalf("unexpected Bing results: %s", output.String())
	}
	if report["bing"].Status != "ok" {
		t.Fatalf("missing engine metadata: %s", output.String())
	}
	engines, err := searchCmd().Flags().GetStringSlice("engines")
	if err != nil || strings.Join(engines, ",") != "duckduckgo,brave,yahoo,bing" {
		t.Fatalf("unexpected default engines: %v, error %v", engines, err)
	}
}

func TestInvalidArguments(t *testing.T) {
	for _, args := range [][]string{
		{"search"},
		{"search", "a", "b"},
		{"search", "query", "--timeout", "0s"},
		{"search", "query", "--engines", "google"},
		{"search", "query", "--wait-until", "invalid"},
		{"fetch", "https://example.com", "--wait-until", "invalid"},
		{"mcp", "--wait-until", "invalid"},
		{"query"},
		{"fetch-content", "https://example.com"},
		{"fetch_content", "https://example.com"},
		{"mcp", "extra"},
		{"mcp", "--transport", "sse"},
		{"mcp", "--timeout", "0s"},
	} {
		cmd := rootCmd()
		cmd.SetArgs(args)
		if err := cmd.Execute(); err == nil {
			t.Fatalf("expected error for %v", args)
		}
	}
}

func TestSearchGroupedStatuses(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "lightpanda")
	script := `#!/bin/sh
input=$(cat)
case "$input" in
  *'www.bing.com/search?'*) printf '%s\n' '{"status":"blocked","error":"Verification required","results":[]}' ;;
  *) printf '%s\n' '{"status":"empty","results":[]}' ;;
esac
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, engines := range []string{"bing", "duckduckgo,bing"} {
		cmd := rootCmd()
		var output bytes.Buffer
		cmd.SetOut(&output)
		cmd.SetArgs([]string{"search", "test", "--engines", engines, "--lightpanda", binary})
		err := cmd.Execute()
		if (err != nil) != (engines == "bing") {
			t.Fatalf("engines %s: unexpected error %v", engines, err)
		}
		var report map[string]struct {
			Status  string `json:"status"`
			Error   string `json:"error"`
			Results []any  `json:"results"`
		}
		if err := json.Unmarshal(output.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
		if len(report) != len(strings.Split(engines, ",")) || report["bing"].Status != "blocked" || report["bing"].Error != "Verification required" || report["bing"].Results == nil {
			t.Fatalf("missing grouped diagnostics: %s", output.String())
		}
		if engines != "bing" && report["duckduckgo"].Status != "empty" {
			t.Fatalf("missing successful empty group: %s", output.String())
		}
	}
}

func TestFetchCommand(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "lightpanda")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\ncase \" $* \" in *' --wait-until networkalmostidle '*) ;; *) exit 9 ;; esac\nprintf '# Markdown\\n'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := rootCmd()
	var output bytes.Buffer
	cmd.SetOut(&output)
	cmd.SetArgs([]string{"fetch", "https://example.com", "--lightpanda", binary, "--timeout", "5s", "--wait-until", "networkalmostidle"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if output.String() != "# Markdown\n" {
		t.Fatalf("unexpected output: %q", output.String())
	}
}

func TestDisableAdblockCLI(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "lightpanda")
	script := `#!/bin/sh
case " $* " in *' --adblock-lists '*) state=enabled ;; *) state=disabled ;; esac
case "$1" in
  run) printf '{"status":"ok","results":[{"url":"https://example.com/","title":"%s"}]}\n' "$state" ;;
  fetch) printf '%s' "$state" ;;
  *) exit 9 ;;
esac
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"search", "fetch"} {
		for _, disabled := range []bool{false, true} {
			t.Run(command+"/"+strconv.FormatBool(disabled), func(t *testing.T) {
				cmd := rootCmd()
				var output bytes.Buffer
				cmd.SetOut(&output)
				target := "https://example.com"
				if command == "search" {
					target = "test"
				}
				args := []string{command, target, "--lightpanda", binary}
				if command == "search" {
					args = append(args, "--engines", "bing")
				}
				if disabled {
					args = append(args, "--disable-adblock")
				}
				cmd.SetArgs(args)
				if err := cmd.Execute(); err != nil {
					t.Fatal(err)
				}
				want := "enabled"
				if disabled {
					want = "disabled"
				}
				if !strings.Contains(output.String(), want) {
					t.Fatalf("expected %s, got %q", want, output.String())
				}
			})
		}
	}
}

func TestDisableAdblockFlagDefaults(t *testing.T) {
	for _, cmd := range rootCmd().Commands() {
		if cmd.Hidden {
			continue
		}
		value, err := cmd.Flags().GetBool("disable-adblock")
		if err != nil || value {
			t.Fatalf("%s: default disable-adblock = %v, error %v", cmd.Name(), value, err)
		}
		if err := cmd.Flags().Set("disable-adblock", "true"); err != nil {
			t.Fatal(err)
		}
		value, err = cmd.Flags().GetBool("disable-adblock")
		if err != nil || !value {
			t.Fatalf("%s: flag did not set disable-adblock: %v, error %v", cmd.Name(), value, err)
		}
	}
}

func TestWaitUntilFlags(t *testing.T) {
	for _, cmd := range rootCmd().Commands() {
		if cmd.Hidden {
			continue
		}
		mode, err := cmd.Flags().GetString("wait-until")
		wantMode, wantTimeout := "", time.Duration(0)
		switch cmd.Name() {
		case "search":
			wantMode, wantTimeout = "domcontentloaded", 20*time.Second
		case "fetch":
			wantMode, wantTimeout = "networkalmostidle", 10*time.Second
		}
		if err != nil || mode != wantMode {
			t.Fatalf("%s: default wait-until %q, error %v", cmd.Name(), mode, err)
		}
		timeout, err := cmd.Flags().GetDuration("timeout")
		if err != nil || timeout != wantTimeout {
			t.Fatalf("%s: default timeout %v, error %v", cmd.Name(), timeout, err)
		}
	}
}

func TestSearchWaitUntilCommand(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "lightpanda")
	script := `#!/bin/sh
input=$(cat)
case "$input" in *'"waitUntil":"networkalmostidle"'*) ;; *) exit 9 ;; esac
printf '%s\n' '{"status":"empty","results":[]}'
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := rootCmd()
	var output bytes.Buffer
	cmd.SetOut(&output)
	cmd.SetArgs([]string{"search", "test", "--engines", "yahoo", "--lightpanda", binary, "--wait-until", "networkalmostidle"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
}

func TestFetchArguments(t *testing.T) {
	for _, args := range [][]string{
		{"fetch"},
		{"fetch", "https://example.com", "extra"},
		{"fetch", "file:///etc/passwd"},
		{"fetch", "https://example.com", "--timeout", "0s"},
		{"fetch", "https://example.com", "--format", "pdf"},
	} {
		cmd := rootCmd()
		cmd.SetArgs(args)
		if err := cmd.Execute(); err == nil {
			t.Fatalf("expected error for %v", args)
		}
	}
}

func TestFetchFormatCommand(t *testing.T) {
	for _, tc := range []struct{ format, dump string }{
		{"", "markdown"},
		{"md", "markdown"},
		{"markdown", "markdown"},
		{"html", "html"},
		{"semantic_tree_text", "semantic_tree_text"},
	} {
		t.Run(tc.format, func(t *testing.T) {
			binary := filepath.Join(t.TempDir(), "lightpanda")
			script := "#!/bin/sh\nwhile [ \"$#\" -gt 0 ]; do\nif [ \"$1\" = '--dump' ]; then printf '%s' \"$2\"; exit 0; fi\nshift\ndone\nexit 9\n"
			if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			cmd := rootCmd()
			var output bytes.Buffer
			cmd.SetOut(&output)
			args := []string{"fetch", "https://example.com", "--lightpanda", binary}
			if tc.format != "" {
				args = append(args, "--format", tc.format)
			}
			cmd.SetArgs(args)
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			if output.String() != tc.dump {
				t.Fatalf("output %q, want %q", output.String(), tc.dump)
			}
		})
	}
	format, err := fetchCmd().Flags().GetString("format")
	if err != nil || format != "md" {
		t.Fatalf("default format %q, error %v", format, err)
	}
}

func TestCommands(t *testing.T) {
	commands := rootCmd().Commands()
	var names []string
	for _, cmd := range commands {
		if cmd.Hidden {
			continue
		}
		if len(cmd.Aliases) != 0 {
			t.Fatalf("unexpected aliases for %s: %v", cmd.Name(), cmd.Aliases)
		}
		names = append(names, cmd.Name())
	}
	if strings.Join(names, ",") != "fetch,mcp,search" {
		t.Fatalf("unexpected commands: %v", names)
	}
}

func TestMCPDisablePrivateURLs(t *testing.T) {
	cmd := mcpCmd()
	disabled, err := cmd.Flags().GetBool("disable-private-urls")
	if err != nil || disabled {
		t.Fatalf("private URLs should be allowed by default: %v, %v", disabled, err)
	}
	if err := cmd.ParseFlags([]string{"--disable-private-urls"}); err != nil {
		t.Fatal(err)
	}
	disabled, err = cmd.Flags().GetBool("disable-private-urls")
	if err != nil || !disabled {
		t.Fatalf("private URLs should be blocked with the flag: %v, %v", disabled, err)
	}
	if err := cmd.ParseFlags([]string{"--disable-private-urls=false"}); err != nil {
		t.Fatal(err)
	}
	disabled, err = cmd.Flags().GetBool("disable-private-urls")
	if err != nil || disabled {
		t.Fatalf("private URLs should be allowed with explicit false: %v, %v", disabled, err)
	}
	if cmd.Flags().Lookup("allow-private-urls") != nil {
		t.Fatal("old allow-private-urls flag should not exist")
	}
}
