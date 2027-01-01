// Package pandaxng searches the web and fetches pages through Lightpanda
// PandaScript.
package pandaxng

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/errgroup"

	"pandaxng/internal/scripts"
)

const userAgent = "AppleWebKit/537.36 (X11; Linux x86_64) (KHTML, like Gecko) Chrome/152.0.0.0 Safari/537.36"

// Engines returns the supported search engine names in default order.
func Engines() []string { return []string{"duckduckgo", "brave", "yahoo", "bing"} }

// Options configures Search. Engines must contain at least one supported name;
// names are trimmed, case-insensitive, and deduplicated. Limit must be 1–50,
// Jobs 1–4, and Timeout 1s–2m inclusive. Binary must name an executable on
// PATH or a path to one. An empty WaitUntil selects domcontentloaded; other
// values must be returned by WaitUntilModes. Language is passed through
// unchanged. BlockPrivateNetworks and DisableAdblock default to false. A nil
// SharedAdblock creates temporary lists per call; a non-nil value shares them,
// unless DisableAdblock is true.
type Options struct {
	Engines              []string
	Limit                int
	Timeout              time.Duration
	Jobs                 int
	Language             string
	WaitUntil            string
	Binary               string
	BlockPrivateNetworks bool
	DisableAdblock       bool
	SharedAdblock        *SharedAdblockLists
}

// Result is a single search result card.
type Result struct {
	URL     string `json:"url"`
	Title   string `json:"title"`
	Content string `json:"content"`
}

// EngineReport contains one engine's result cards and diagnostics.
type EngineReport struct {
	Status  string   `json:"status"`
	Results []Result `json:"results"`
	URL     string   `json:"url,omitempty"`
	Title   string   `json:"title,omitempty"`
	Error   string   `json:"error,omitempty"`
	Elapsed float64  `json:"elapsed"`
}

// Report keeps each engine's result cards and diagnostics under its name.
type Report map[string]EngineReport

// Search queries the selected engines concurrently and returns their reports.
// Validation errors are returned before any browser starts; per-engine failures
// stay in the report. Each engine's stdout is limited to 32 MiB; exceeding it
// produces an error report. Only the last 2000 bytes of stderr are retained for
// diagnostics.
func Search(ctx context.Context, query string, options Options) (Report, error) {
	report := Report{}
	if strings.TrimSpace(query) == "" || utf8.RuneCountInString(query) > 2000 {
		return report, fmt.Errorf("query must contain 1–2000 characters")
	}
	if options.Limit < 1 || options.Limit > 50 || options.Jobs < 1 || options.Jobs > 4 {
		return report, fmt.Errorf("limit must be 1–50 and jobs must be 1–4")
	}
	if options.Timeout < time.Second || options.Timeout > 2*time.Minute {
		return report, fmt.Errorf("timeout must be between 1s and 2m")
	}
	waitUntil, err := NormalizeWaitUntil(options.WaitUntil, DefaultSearchWaitUntil)
	if err != nil {
		return report, err
	}
	options.WaitUntil = waitUntil
	var engines []string
	for _, name := range options.Engines {
		name = strings.ToLower(strings.TrimSpace(name))
		if !slices.Contains(Engines(), name) {
			return report, fmt.Errorf("unknown engine %q; use --list-engines", name)
		}
		if !slices.Contains(engines, name) {
			engines = append(engines, name)
		}
	}
	if len(engines) == 0 {
		return report, fmt.Errorf("select at least one engine")
	}
	binary, err := exec.LookPath(options.Binary)
	if err != nil {
		return report, fmt.Errorf("Lightpanda not found: %w", err)
	}
	options.Binary = binary
	adblockArgs, adblockFiles, cleanup, err := prepareAdblockLists(options.DisableAdblock, options.SharedAdblock)
	if err != nil {
		return report, err
	}
	defer cleanup()
	reports := make([]EngineReport, len(engines))
	semaphore := make(chan struct{}, options.Jobs)
	var group errgroup.Group
	for i, engine := range engines {
		group.Go(func() error {
			select {
			case semaphore <- struct{}{}:
				defer func() { <-semaphore }()
				reports[i] = runEngine(ctx, engine, query, options, adblockArgs, adblockFiles)
			case <-ctx.Done():
				reports[i] = EngineReport{Status: "error", Results: []Result{}, Error: ctx.Err().Error()}
			}
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return report, fmt.Errorf("run search engines: %w", err)
	}
	// Populate the map only after workers finish; concurrent map writes are unsafe.
	for i, engine := range engines {
		report[engine] = reports[i]
	}
	return report, nil
}

func searchURL(engine, query string, limit int) string {
	endpoint, parameter := "https://html.duckduckgo.com/html/", "q"
	values := url.Values{}
	switch engine {
	case "brave":
		endpoint = "https://search.brave.com/search"
		values.Set("source", "web")
	case "yahoo":
		endpoint, parameter = "https://search.yahoo.com/search", "p"
	case "bing":
		endpoint = "https://www.bing.com/search"
		values.Set("count", strconv.Itoa(limit))
	}
	values.Set(parameter, query)
	return endpoint + "?" + values.Encode()
}

func makeScript(engine, query string, options Options) string {
	if options.WaitUntil == "" {
		options.WaitUntil = DefaultSearchWaitUntil
	}
	request, _ := json.Marshal(struct {
		URL       string `json:"url"`
		Limit     int    `json:"limit"`
		Timeout   int64  `json:"timeout"`
		WaitUntil string `json:"waitUntil"`
	}{searchURL(engine, query, options.Limit), options.Limit, options.Timeout.Milliseconds(), options.WaitUntil})
	// Engine names are validated before reading these embedded files.
	common, _ := scripts.Parsers.ReadFile("common.js")
	parser, _ := scripts.Parsers.ReadFile("engines/" + engine + ".js")
	return "const request = " + string(request) + ";\n" + string(common) + "\n" + string(parser)
}

func runEngine(ctx context.Context, engine, query string, options Options, adblockArgs []string, adblockFiles []*os.File) (report EngineReport) {
	started := time.Now()
	report = EngineReport{Status: "error", Results: []Result{}}
	defer func() { report.Elapsed = time.Since(started).Seconds() }()
	ctx, cancel := context.WithTimeout(ctx, options.Timeout+3*time.Second)
	defer cancel()
	millis := strconv.FormatInt(options.Timeout.Milliseconds(), 10)
	cmd := exec.CommandContext(ctx, options.Binary, "run", "-",
		"--user-agent", userAgent, "--insecure-disable-tls-host-verification",
		"--locale", options.Language, "--http-timeout", millis, "--watchdog-ms", millis,
		"--http-max-response-size", "16777216", "--v8-max-heap-mb", "256", "--log-level", "error")
	cmd.Args = append(cmd.Args, adblockArgs...)
	cmd.ExtraFiles = adblockFiles
	if options.BlockPrivateNetworks {
		cmd.Args = append(cmd.Args, "--block-private-networks")
	}
	cmd.WaitDelay = time.Second
	cmd.Env = browserEnv()
	cmd.Stdin = strings.NewReader(makeScript(engine, query, options))
	stdout := boundedOutput{limit: maxBrowserStdout}
	stderr := boundedOutput{limit: maxBrowserStderr, tail: true}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := browserOutputError(ctx, cmd.Run(), &stdout, &stderr); err != nil {
		report.Error = err.Error()
		if !stdout.overflow && (ctx.Err() == context.DeadlineExceeded || strings.Contains(strings.ToLower(report.Error), "navigation timed out")) {
			report.Status = "timeout"
		}
		return report
	}
	var data EngineReport
	if err := json.Unmarshal(stdout.data, &data); err != nil {
		report.Error = "invalid PandaScript response: " + err.Error()
		return report
	}
	if !slices.Contains([]string{"ok", "empty", "blocked", "parse_error", "error"}, data.Status) || data.Results == nil {
		report.Error = "invalid PandaScript status or results"
		return report
	}
	report.Status, report.URL, report.Title, report.Error = data.Status, data.URL, data.Title, data.Error
	if data.Status != "ok" {
		return report
	}
	var seen []string
	for _, row := range data.Results {
		row.URL = normalizeURL(engine, row.URL)
		row.Title = strings.TrimSpace(row.Title)
		if row.URL == "" || row.Title == "" || slices.Contains(seen, row.URL) {
			continue
		}
		seen = append(seen, row.URL)
		report.Results = append(report.Results, row)
		if len(report.Results) >= options.Limit {
			break
		}
	}
	if len(report.Results) == 0 {
		report.Status, report.Error = "parse_error", "no valid web results after URL validation"
	}
	return report
}

func normalizeURL(engine, raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	var target string
	if engine == "duckduckgo" && (host == "duckduckgo.com" || strings.HasSuffix(host, ".duckduckgo.com")) && strings.HasPrefix(u.Path, "/l/") {
		target = u.Query().Get("uddg")
	} else if engine == "yahoo" && host == "r.search.yahoo.com" {
		if _, tail, ok := strings.Cut(u.EscapedPath(), "/RU="); ok {
			target, _, _ = strings.Cut(tail, "/RK=")
			target, err = url.PathUnescape(target)
			if err != nil {
				return ""
			}
		}
	}
	if engine == "bing" && (host == "bing.com" || strings.HasSuffix(host, ".bing.com")) && u.Path == "/ck/a" {
		target = u.Query().Get("u")
		if target == "" {
			return ""
		}
		if encoded, ok := strings.CutPrefix(target, "a1"); ok {
			decoded, err := base64.URLEncoding.DecodeString(encoded)
			if err != nil {
				decoded, err = base64.RawURLEncoding.DecodeString(encoded)
			}
			if err != nil {
				return ""
			}
			target = string(decoded)
			if target == "" {
				return ""
			}
		}
	}
	if target != "" {
		u, err = url.Parse(target)
		if err != nil {
			return ""
		}
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return ""
	}
	u.Fragment, u.RawFragment = "", ""
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String()
}
