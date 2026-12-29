package usage

import (
	"fmt"
	"io"
	"time"

	"github.com/jdziat/llm-usage-tracker/pkg/core"
)

const (
	terminalClear          = "\033[H\033[2J"
	minRefreshInterval     = 500 * time.Millisecond
	maxRefreshInterval     = 86400 * time.Second
	defaultRefreshInterval = 5 * time.Second
)

var liveMinRefreshInterval = minRefreshInterval

func clampRefreshInterval(interval time.Duration) time.Duration {
	if interval <= 0 {
		return defaultRefreshInterval
	}
	if liveMinRefreshInterval > 0 && interval < liveMinRefreshInterval {
		return liveMinRefreshInterval
	}
	if interval > maxRefreshInterval {
		return maxRefreshInterval
	}
	return interval
}

func runLive(q core.Query, opts RenderOptions, out, stderr io.Writer, stop <-chan struct{}) error {
	interval := clampRefreshInterval(opts.refreshInterval)
	for {
		select {
		case <-stop:
			return nil
		default:
		}

		res, err := core.LoadAndAggregate(q, nil)
		if err != nil {
			return err
		}
		for _, w := range res.Warnings {
			if opts.Debug {
				fmt.Fprintln(stderr, "warning:", warningString(w))
			}
		}
		fmt.Fprint(out, terminalClear)
		renderReport(out, res, q, opts)

		timer := time.NewTimer(interval)
		select {
		case <-stop:
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}
