package pandaxng

import (
	"context"
	"fmt"
	"strings"
)

const (
	maxBrowserStdout = 32 << 20
	maxBrowserStderr = 2000
)

// boundedOutput retains either the beginning or the end of a stream. Writes
// always consume the entire input so a child cannot block on a full pipe.
type boundedOutput struct {
	data     []byte
	limit    int
	tail     bool
	overflow bool
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	n := len(p)
	if b.tail {
		if n >= b.limit {
			p = p[n-b.limit:]
			b.data = b.data[:0]
		} else if excess := len(b.data) + n - b.limit; excess > 0 {
			copy(b.data, b.data[excess:])
			b.data = b.data[:len(b.data)-excess]
		}
	} else if n > b.limit-len(b.data) {
		b.overflow = true
		p = p[:b.limit-len(b.data)]
	}
	needed := len(b.data) + len(p)
	if needed > cap(b.data) {
		capacity := max(needed, min(b.limit, 2*cap(b.data)))
		data := make([]byte, len(b.data), capacity)
		copy(data, b.data)
		b.data = data
	}
	b.data = append(b.data, p...)
	return n, nil
}

func browserOutputError(ctx context.Context, runErr error, stdout, stderr *boundedOutput) error {
	if runErr != nil && ctx.Err() != nil {
		runErr = ctx.Err()
	}
	if stdout.overflow {
		if runErr != nil {
			runErr = fmt.Errorf("stdout exceeds 32 MiB limit: %w", runErr)
		} else {
			runErr = fmt.Errorf("stdout exceeds 32 MiB limit")
		}
	}
	if runErr != nil {
		if detail := strings.TrimSpace(string(stderr.data)); detail != "" {
			return fmt.Errorf("%w: %s", runErr, detail)
		}
	}
	return runErr
}
