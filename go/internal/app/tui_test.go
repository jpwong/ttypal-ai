package app

import "testing"

func TestFeedHandlesCRLFAndANSI(t *testing.T) {
	m := &tuiModel{}
	m.feed([]byte("a\r\n\x1b[31mb\x1b[0m\n"))
	if len(m.lines) != 2 || m.lines[0] != "a" || m.lines[1] != "b" {
		t.Fatalf("lines = %#v", m.lines)
	}
	if m.current != "" {
		t.Fatalf("current = %q", m.current)
	}
}

func TestFeedHandlesBackspaceAndCR(t *testing.T) {
	m := &tuiModel{}
	m.feed([]byte("abc\bX\rY"))
	if m.current != "Y" {
		t.Fatalf("current = %q", m.current)
	}
}

func TestFeedHandlesTab(t *testing.T) {
	m := &tuiModel{}
	m.feed([]byte("a\tb"))
	if m.current != "a    b" {
		t.Fatalf("current = %q", m.current)
	}
}

func TestFeedHoldsIncompleteUTF8(t *testing.T) {
	m := &tuiModel{}
	m.feed([]byte{0xe4, 0xbd}) // first two bytes of 你
	if m.current != "" {
		t.Fatalf("current = %q", m.current)
	}
	m.feed([]byte{0xa0})
	if m.current != "你" {
		t.Fatalf("current = %q", m.current)
	}
}

func TestTruncateLine(t *testing.T) {
	if got := truncateLine("abcdef", 3); got != "abc" {
		t.Fatalf("truncate = %q", got)
	}
	if got := truncateLine("ab", 3); got != "ab" {
		t.Fatalf("truncate = %q", got)
	}
	if got := truncateLine("abc", 0); got != "" {
		t.Fatalf("truncate = %q", got)
	}
}

func TestScrollClamped(t *testing.T) {
	m := &tuiModel{height: 10}
	m.lines = []string{"1", "2", "3"}
	m.scrollBy(100)
	if m.scroll < 0 {
		t.Fatalf("scroll = %d", m.scroll)
	}
	m.scrollBy(-100)
	if m.scroll != 0 {
		t.Fatalf("scroll = %d", m.scroll)
	}
}
