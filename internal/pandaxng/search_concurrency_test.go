package pandaxng

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSearchProcessParallelism(t *testing.T) {
	for _, jobs := range []int{1, 2, 4} {
		t.Run(fmt.Sprint(jobs), func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range []string{"active", "peak"} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("0\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			eventsPath := filepath.Join(dir, "events")
			if err := exec.Command("mkfifo", eventsPath).Run(); err != nil {
				t.Fatal(err)
			}
			events, err := os.OpenFile(eventsPath, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer events.Close()
			quotedDir := "'" + strings.ReplaceAll(dir, "'", "'\\''") + "'"
			binary := fakeFetchBinary(t, "dir="+quotedDir+"\n"+`set -e
(
  flock -x 9
  read -r active < "$dir/active"
  active=$((active + 1))
  printf '%s\n' "$active" > "$dir/active"
  read -r peak < "$dir/peak"
  if [ "$active" -gt "$peak" ]; then printf '%s\n' "$active" > "$dir/peak"; fi
) 9>"$dir/lock"
trap '(
  flock -x 9
  read -r active < "$dir/active"
  printf "%s\n" "$((active - 1))" > "$dir/active"
) 9>"$dir/lock"' EXIT
mkfifo "$dir/$$"
printf '%s\n' "$$" > "$dir/events"
read -r release < "$dir/$$"
printf '{"status":"empty","results":[]}'
`)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			options := testOptions()
			options.Jobs, options.Binary, options.Timeout, options.DisableAdblock = jobs, binary, 10*time.Second, true
			type searchResult struct {
				report Report
				err    error
			}
			done := make(chan searchResult, 1)
			go func() {
				report, err := Search(ctx, "test", options)
				done <- searchResult{report: report, err: err}
			}()
			started := make(chan string, len(options.Engines))
			go func() {
				scanner := bufio.NewScanner(events)
				for scanner.Scan() {
					started <- scanner.Text()
				}
				close(started)
			}()
			next := func() string {
				t.Helper()
				select {
				case pid, ok := <-started:
					if !ok {
						t.Fatal("event stream closed")
					}
					return pid
				case result := <-done:
					t.Fatalf("search finished before all processes started: %+v, %v", result.report, result.err)
				case <-ctx.Done():
					t.Fatalf("waiting for browser process: %v", ctx.Err())
				}
				return ""
			}
			pending := make([]string, 0, len(options.Engines))
			for range jobs {
				pending = append(pending, next())
			}
			received := jobs
			var releaseFiles []*os.File
			defer func() {
				for _, f := range releaseFiles {
					f.Close()
				}
			}()
			for len(pending) > 0 {
				pid := pending[0]
				pending = pending[1:]
				if _, err := strconv.Atoi(pid); err != nil {
					t.Fatalf("invalid process ID %q: %v", pid, err)
				}
				f, err := os.OpenFile(filepath.Join(dir, pid), os.O_RDWR, 0)
				if err != nil {
					t.Fatal(err)
				}
				releaseFiles = append(releaseFiles, f)
				if _, err := f.WriteString("release\n"); err != nil {
					t.Fatal(err)
				}
				if received < len(options.Engines) {
					pending = append(pending, next())
					received++
				}
			}
			select {
			case result := <-done:
				if result.err != nil || len(result.report) != len(options.Engines) {
					t.Fatalf("report %+v, error %v", result.report, result.err)
				}
				for name, engine := range result.report {
					if engine.Status != "empty" {
						t.Fatalf("%s: unexpected report %+v", name, engine)
					}
				}
			case <-ctx.Done():
				t.Fatalf("waiting for search: %v", ctx.Err())
			}
			for name, want := range map[string]string{"active": "0", "peak": strconv.Itoa(jobs)} {
				got, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil || strings.TrimSpace(string(got)) != want {
					t.Fatalf("%s = %q, want %s, error %v", name, got, want, err)
				}
			}
		})
	}
}
