package pandaxng

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// FetchOptions configures FetchContent. Timeout is required and must be between
// 1s and 2m inclusive; Binary must name an executable on PATH or a path to one.
// An empty WaitUntil selects networkalmostidle; other values must be returned by
// WaitUntilModes. An empty Format selects md; markdown is an alias for md.
// Language is passed through unchanged. BlockPrivateNetworks and DisableAdblock
// default to false. A nil SharedAdblock creates temporary lists per call; a
// non-nil value shares them, unless DisableAdblock is true.
type FetchOptions struct {
	Binary               string
	Timeout              time.Duration
	Language             string
	WaitUntil            string
	Format               string
	BlockPrivateNetworks bool
	DisableAdblock       bool
	SharedAdblock        *SharedAdblockLists
}

// DefaultFetchFormat is the output format used when FetchOptions.Format is
// empty.
const DefaultFetchFormat = "md"

// FetchFormats returns the accepted fetch output format names.
func FetchFormats() []string { return []string{"md", "html", "semantic_tree_text"} }

// FetchContent loads an HTTP(S) page with JavaScript and returns its selected dump.
// This local helper permits private network URLs; it is not an SSRF boundary.
// A failed attempt using any wait mode except domcontentloaded is retried once
// with domcontentloaded unless the caller's context is canceled. Each attempt
// retains at most 32 MiB of stdout; exceeding it fails the attempt. On errors,
// only the last 2000 bytes of stderr are retained for diagnostics.
func FetchContent(ctx context.Context, rawURL string, options FetchOptions) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return "", fmt.Errorf("URL must be an absolute http(s) URL without credentials")
	}
	if options.Timeout < time.Second || options.Timeout > 2*time.Minute {
		return "", fmt.Errorf("timeout must be between 1s and 2m")
	}
	var dump string
	switch options.Format {
	case "", "md", "markdown":
		dump = "markdown"
	case "html", "semantic_tree_text":
		dump = options.Format
	default:
		return "", fmt.Errorf("format must be one of: %s (markdown is an alias for md)", strings.Join(FetchFormats(), ", "))
	}
	waitUntil, err := NormalizeWaitUntil(options.WaitUntil, DefaultFetchWaitUntil)
	if err != nil {
		return "", err
	}
	binary, err := exec.LookPath(options.Binary)
	if err != nil {
		return "", fmt.Errorf("Lightpanda not found: %w", err)
	}
	adblockArgs, adblockFiles, cleanup, err := prepareAdblockLists(options.DisableAdblock, options.SharedAdblock)
	if err != nil {
		return "", err
	}
	defer cleanup()
	millis := strconv.FormatInt(options.Timeout.Milliseconds(), 10)
	content, err := fetchAttempt(ctx, binary, u.String(), dump, waitUntil, millis, options, adblockArgs, adblockFiles)
	if err != nil && waitUntil != "domcontentloaded" && ctx.Err() == nil {
		return fetchAttempt(ctx, binary, u.String(), dump, "domcontentloaded", millis, options, adblockArgs, adblockFiles)
	}
	return content, err
}

func fetchAttempt(ctx context.Context, binary, rawURL, dump, waitUntil, millis string, options FetchOptions, adblockArgs []string, adblockFiles []*os.File) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, options.Timeout+3*time.Second)
	defer cancel()
	args := []string{
		"fetch",
		"--log-format", "pretty", "--log-level", "info", "--dump", dump,
		"--user-agent", userAgent, "--insecure-disable-tls-host-verification",
		"--locale", options.Language, "--http-timeout", millis, "--watchdog-ms", millis,
		"--wait-until", waitUntil, "--wait-ms", millis, "--terminate-ms", millis,
		"--http-max-response-size", "16777216", "--v8-max-heap-mb", "256",
	}
	args = append(args, adblockArgs...)
	if options.BlockPrivateNetworks {
		args = append(args, "--block-private-networks")
	}
	args = append(args, rawURL)
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.ExtraFiles = adblockFiles
	cmd.Env = browserEnv()
	cmd.WaitDelay = time.Second
	stdout := boundedOutput{limit: maxBrowserStdout}
	stderr := boundedOutput{limit: maxBrowserStderr, tail: true}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := browserOutputError(ctx, cmd.Run(), &stdout, &stderr); err != nil {
		return "", fmt.Errorf("fetch content: %w", err)
	}
	return string(stdout.data), nil
}

func browserEnv() []string {
	env := []string{}
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "LP_") {
			env = append(env, entry)
		}
	}
	return env
}
