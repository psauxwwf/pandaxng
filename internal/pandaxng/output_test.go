package pandaxng

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBoundedOutputLargeWrites(t *testing.T) {
	exact := boundedOutput{limit: 5}
	if n, err := exact.Write([]byte("abcde")); err != nil || n != 5 || exact.overflow || string(exact.data) != "abcde" {
		t.Fatalf("exact limit: n = %d, err = %v, output = %q, overflow = %v", n, err, exact.data, exact.overflow)
	}
	stdout := boundedOutput{limit: 5}
	for _, input := range []string{"ab", "cdefgh", "ij"} {
		if n, err := stdout.Write([]byte(input)); err != nil || n != len(input) {
			t.Fatalf("Write(%q) = %d, %v", input, n, err)
		}
	}
	if string(stdout.data) != "abcde" || !stdout.overflow {
		t.Fatalf("stdout = %q, overflow = %v", stdout.data, stdout.overflow)
	}
	tail := boundedOutput{limit: 5, tail: true}
	for _, input := range []string{"a", "bc", "def", "ghijklmn", "op"} {
		if n, err := tail.Write([]byte(input)); err != nil || n != len(input) {
			t.Fatalf("Write(%q) = %d, %v", input, n, err)
		}
	}
	if string(tail.data) != "lmnop" {
		t.Fatalf("stderr tail = %q", tail.data)
	}
}

func TestFetchStdoutOverflow(t *testing.T) {
	binary := fakeFetchBinary(t, `dd if=/dev/zero bs=1048576 count=33 2>/dev/null
printf 'overflow diagnostic' >&2
`)
	content, err := FetchContent(context.Background(), "https://example.com", FetchOptions{
		Binary: binary, Timeout: 30 * time.Second, WaitUntil: "domcontentloaded", DisableAdblock: true,
	})
	if content != "" || err == nil || !strings.Contains(err.Error(), "stdout exceeds 32 MiB") || !strings.Contains(err.Error(), "overflow diagnostic") {
		t.Fatalf("content length %d, error %v", len(content), err)
	}
}

func TestSearchStdoutOverflow(t *testing.T) {
	options := testOptions()
	options.Binary = fakeFetchBinary(t, `dd if=/dev/zero bs=1048576 count=33 2>/dev/null
printf 'overflow diagnostic' >&2
`)
	options.Engines = []string{"brave"}
	options.Timeout = 30 * time.Second
	options.DisableAdblock = true
	report, err := Search(context.Background(), "test", options)
	if err != nil {
		t.Fatal(err)
	}
	engine := report["brave"]
	if engine.Status != "error" || !strings.Contains(engine.Error, "stdout exceeds 32 MiB") || !strings.Contains(engine.Error, "overflow diagnostic") {
		t.Fatalf("unexpected report: %+v", engine)
	}
}

func TestBrowserStderrTail(t *testing.T) {
	binary := fakeFetchBinary(t, `printf 'old-marker' >&2
dd if=/dev/zero bs=4096 count=4 2>/dev/null | tr '\000' x >&2
printf 'tail-marker' >&2
exit 23
`)
	for _, mode := range []string{"fetch", "search"} {
		t.Run(mode, func(t *testing.T) {
			var detail string
			if mode == "fetch" {
				_, err := FetchContent(context.Background(), "https://example.com", FetchOptions{
					Binary: binary, Timeout: 10 * time.Second, WaitUntil: "domcontentloaded", DisableAdblock: true,
				})
				if err == nil {
					t.Fatal("expected error")
				}
				detail = err.Error()
			} else {
				options := testOptions()
				options.Binary, options.Engines, options.Timeout, options.DisableAdblock = binary, []string{"brave"}, 10*time.Second, true
				report, err := Search(context.Background(), "test", options)
				if err != nil || report["brave"].Status != "error" {
					t.Fatalf("report %+v, error %v", report, err)
				}
				detail = report["brave"].Error
			}
			if strings.Contains(detail, "old-marker") || !strings.Contains(detail, "tail-marker") || !strings.Contains(detail, "exit status 23") || len(detail) > maxBrowserStderr+100 {
				t.Fatalf("unexpected diagnostics: length %d, %q", len(detail), detail)
			}
		})
	}
}

func TestBrowserCancellationDuringExecution(t *testing.T) {
	for _, mode := range []string{"fetch", "search"} {
		t.Run(mode, func(t *testing.T) {
			fifo := filepath.Join(t.TempDir(), "ready")
			if err := exec.Command("mkfifo", fifo).Run(); err != nil {
				t.Fatal(err)
			}
			reader, err := os.OpenFile(fifo, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			t.Setenv("PANDAXNG_TEST_READY", fifo)
			binary := fakeFetchBinary(t, `printf 'before cancellation' >&2
printf x > "$PANDAXNG_TEST_READY"
exec sleep 30
`)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				if mode == "fetch" {
					_, err := FetchContent(ctx, "https://example.com", FetchOptions{
						Binary: binary, Timeout: 10 * time.Second, WaitUntil: "domcontentloaded", DisableAdblock: true,
					})
					done <- err
					return
				}
				options := testOptions()
				options.Binary, options.Engines, options.Timeout, options.DisableAdblock = binary, []string{"brave"}, 10*time.Second, true
				report, err := Search(ctx, "test", options)
				if err != nil {
					done <- err
				} else if engine := report["brave"]; engine.Status != "error" || !strings.Contains(engine.Error, context.Canceled.Error()) || !strings.Contains(engine.Error, "before cancellation") {
					done <- fmt.Errorf("unexpected report: %+v", engine)
				} else {
					done <- nil
				}
			}()
			ready := make(chan error, 1)
			go func() {
				var b [1]byte
				_, err := io.ReadFull(reader, b[:])
				ready <- err
			}()
			select {
			case err := <-ready:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("browser did not start")
			}
			cancel()
			select {
			case err := <-done:
				if mode == "fetch" {
					if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "before cancellation") {
						t.Fatalf("unexpected fetch error: %v", err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("browser did not stop after cancellation")
			}
		})
	}
}
