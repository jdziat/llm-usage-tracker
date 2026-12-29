package usage

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

type progressIndicator struct {
	w           io.Writer
	lifecycleMu sync.Mutex
	mu          sync.Mutex
	writeMu     sync.Mutex
	wg          sync.WaitGroup
	done        chan struct{}
	message     string
	running     bool
	interval    time.Duration
}

func newProgressIndicator(w io.Writer) *progressIndicator {
	return &progressIndicator{w: w, interval: 120 * time.Millisecond}
}

func (p *progressIndicator) Start() {
	if p == nil || p.w == nil {
		return
	}
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()

	p.mu.Lock()
	if p.running {
		p.mu.Unlock()
		return
	}
	done := make(chan struct{})
	p.done = done
	p.running = true
	p.wg.Add(1)
	p.mu.Unlock()

	go p.loop(done)
}

func (p *progressIndicator) Close() {
	if p == nil {
		return
	}
	p.lifecycleMu.Lock()
	defer p.lifecycleMu.Unlock()

	p.mu.Lock()
	if !p.running {
		p.mu.Unlock()
		return
	}
	p.running = false
	done := p.done
	p.done = nil
	close(done)
	p.mu.Unlock()

	p.wg.Wait()

	if p.w != nil {
		p.writeMu.Lock()
		fmt.Fprint(p.w, "\r"+strings.Repeat(" ", 100)+"\r")
		p.writeMu.Unlock()
	}
}

func (p *progressIndicator) Set(message string) {
	if p == nil {
		return
	}
	clean := sanitizeTerminal(message)
	p.mu.Lock()
	p.message = clean
	p.mu.Unlock()
}

func (p *progressIndicator) Done(message string) {
	if p == nil || p.w == nil {
		return
	}
	clean := sanitizeTerminal(message)
	p.mu.Lock()
	p.message = ""
	p.mu.Unlock()

	p.writeMu.Lock()
	fmt.Fprint(p.w, "\r"+strings.Repeat(" ", 100)+"\r")
	fmt.Fprintln(p.w, clean)
	p.writeMu.Unlock()
}

func (p *progressIndicator) loop(done <-chan struct{}) {
	defer p.wg.Done()
	interval := p.interval
	if interval <= 0 {
		interval = 120 * time.Millisecond
	}
	frames := []string{"-", "\\", "|", "/"}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	i := 0
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			p.mu.Lock()
			msg := p.message
			p.mu.Unlock()
			if msg != "" {
				p.writeMu.Lock()
				fmt.Fprintf(p.w, "\r%s %s", frames[i%len(frames)], truncateProgress(msg, 96))
				p.writeMu.Unlock()
				i++
			}
		}
	}
}

func truncateProgress(s string, n int) string {
	return truncateRunes(sanitizeTerminal(s), n)
}
