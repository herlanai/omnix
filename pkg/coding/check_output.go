package coding

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/herlanai/omnix/pkg/terminal"
)

// Keep the initial diagnostics and final summary without buffering or writing
// the middle of large logs to disk. os/exec serializes writes to a shared sink.
type checkOutput struct {
	head, tail [8 << 10]byte
	total      int64
	next       int
}

func (b *checkOutput) Write(p []byte) (int, error) {
	n := len(p)
	if b.total < int64(len(b.head)) {
		p = p[copy(b.head[b.total:], p):]
	}
	b.total += int64(n)
	for len(p) > 0 {
		k := copy(b.tail[b.next:], p)
		b.next = (b.next + k) % len(b.tail)
		p = p[k:]
	}
	return n, nil
}

func (b *checkOutput) String() string {
	const limit = int64(len(b.head) + len(b.tail))
	if b.total <= limit {
		end := min(b.total, int64(len(b.head)))
		return checkText(string(b.head[:end]) + string(b.tail[:b.total-end]))
	}
	tail := string(b.tail[b.next:]) + string(b.tail[:b.next])
	return fmt.Sprintf("%s\n[%d bytes omitted]\n%s", checkText(string(b.head[:])), b.total-limit, checkText(tail))
}

func checkText(s string) string {
	s = terminal.Sanitize(strings.ToValidUTF8(s, "?"))
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}
