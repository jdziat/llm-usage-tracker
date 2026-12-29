package usage

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestProgressSanitizesTerminalAndTruncatesRunes(t *testing.T) {
	got := truncateProgress("scan \x1b[31mred\x1b[0m \x1b]0;title\x07\r\n日本語テスト文字列", 18)
	if strings.ContainsAny(got, "\x1b\x07\r\n") {
		t.Fatalf("truncateProgress leaked control characters: %q", got)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("truncateProgress produced invalid UTF-8: %q", got)
	}
	if utf8.RuneCountInString(got) > 18 {
		t.Fatalf("truncateProgress rune length = %d, want <= 18 (%q)", utf8.RuneCountInString(got), got)
	}

	var buf bytes.Buffer
	p := newProgressIndicator(&buf)
	p.interval = 2 * time.Millisecond
	p.Start()
	p.Set("scanning \x1b[2Jdir\x1b]0;evil\x07\r\nnext")
	time.Sleep(15 * time.Millisecond)
	p.Done("Scanned \x1b[31m42\x1b[0m files\x1b]52;c;YQ==\x07\r\nok")
	p.Close()

	out := buf.String()
	if strings.ContainsAny(out, "\x1b\x07") {
		t.Fatalf("progress output leaked ESC/BEL sequences: %q", out)
	}
	if !strings.Contains(out, "Scanned 42 files ok") {
		t.Fatalf("progress output missing sanitized Done line: %q", out)
	}
}

func TestProgressConcurrencyPostCloseAndRestart(t *testing.T) {
	var buf bytes.Buffer
	p := newProgressIndicator(&buf)
	p.interval = time.Millisecond

	p.Start()
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				p.Set(fmt.Sprintf("worker-%d step-%d", id, i))
				if i%10 == 0 {
					p.Done(fmt.Sprintf("worker-%d done-%d", id, i))
				}
			}
		}(g)
	}
	time.Sleep(10 * time.Millisecond)
	p.Close()
	wg.Wait()

	// Writing to the buffer immediately after Close must be race-free.
	buf.WriteString("post-close-marker\n")
	if !strings.Contains(buf.String(), "post-close-marker") {
		t.Fatal("post-close write missing from buffer")
	}

	// Second Start/Close cycle must not panic on a closed channel.
	p.Start()
	p.Set("second cycle")
	time.Sleep(10 * time.Millisecond)
	p.Close()
	buf.WriteString("second-close-marker\n")
	if !strings.Contains(buf.String(), "second-close-marker") {
		t.Fatal("second-close write missing from buffer")
	}
}
