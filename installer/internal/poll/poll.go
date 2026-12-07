// Package poll waits for a condition that another process brings about,
// such as a server starting to answer.
package poll

import (
	"context"
	"fmt"
	"time"
)

// Until calls check every interval until it reports done, ctx ends or
// timeout passes. On timeout the last error of check is included.
func Until(ctx context.Context, timeout, interval time.Duration, what string, check func(context.Context) (bool, error)) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var last error
	for {
		done, err := check(ctx)
		if done {
			return nil
		}
		last = err
		select {
		case <-ctx.Done():
			if last != nil {
				return fmt.Errorf("%s: no success within %s: %w", what, timeout, last)
			}
			return fmt.Errorf("%s: no success within %s", what, timeout)
		case <-time.After(interval):
		}
	}
}
