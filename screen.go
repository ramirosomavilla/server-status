package main

import (
	"fmt"
	"math"
	"strings"
	"unicode/utf8"
)

// role is a semantic color. The palette maps roles to escapes for either a
// 256-color terminal (SSH) or the 16-color Linux console (tty1).
type role uint8

const (
	rText role = iota
	rDim
	rAccent
	rBorder
	rBorderF
	rKey // black on yellow: key caps, active tab, selection
	rWarn
	rCrit
	rEmpty // empty meter cells
	rG0    // gradient, low → high
	rG1
	rG2
	rG3
	rG4
	rCount
)

var (
	palette [rCount]string
	rich    bool // unicode-rich glyphs (braille, rounded corners) and 256 colors
	glyph   struct {
		tl, tr, bl, br, hz, vt string
		meterOn, meterOff      string
		up, down, dot          string
	}
)

func initPalette(richMode bool) {
	rich = richMode
	if rich {
		f := func(fg int, bold bool) string {
			b := ""
			if bold {
				b = "1;"
			}
			return fmt.Sprintf("\x1b[0;%s38;5;%d;48;5;16m", b, fg)
		}
		palette = [rCount]string{
			rText: f(223, false), rDim: f(137, false), rAccent: f(220, true),
			rBorder: f(94, false), rBorderF: f(220, false),
			rKey:  "\x1b[0;1;38;5;16;48;5;220m",
			rWarn: f(208, true), rCrit: f(196, true), rEmpty: f(236, false),
			rG0: f(178, false), rG1: f(220, false), rG2: f(214, false), rG3: f(208, false), rG4: f(196, false),
		}
		glyph.tl, glyph.tr, glyph.bl, glyph.br, glyph.hz, glyph.vt = "╭", "╮", "╰", "╯", "─", "│"
		glyph.meterOn, glyph.meterOff = "■", "■"
		glyph.up, glyph.down, glyph.dot = "↑", "↓", "●"
	} else {
		f := func(code string) string { return "\x1b[0;" + code + ";40m" }
		palette = [rCount]string{
			rText: f("1;33"), rDim: f("33"), rAccent: f("1;33"),
			rBorder: f("33"), rBorderF: f("1;33"),
			rKey:  "\x1b[0;30;43m",
			rWarn: f("1;31"), rCrit: f("1;31"), rEmpty: f("1;30"),
			rG0: f("33"), rG1: f("1;33"), rG2: f("1;33"), rG3: f("31"), rG4: f("1;31"),
		}
		glyph.tl, glyph.tr, glyph.bl, glyph.br, glyph.hz, glyph.vt = "┌", "┐", "└", "┘", "─", "│"
		glyph.meterOn, glyph.meterOff = "█", "░"
		glyph.up, glyph.down, glyph.dot = "^", "v", "*"
	}
}

// grad maps a 0-100 value to a gradient color.
func grad(p float64) role {
	switch {
	case p >= 90:
		return rG4
	case p >= 75:
		return rG3
	case p >= 55:
		return rG2
	case p >= 25:
		return rG1
	}
	return rG0
}

type cell struct {
	r rune
	s role
}

type screen struct {
	w, h int
	c    []cell
	prev []string
}

func (s *screen) resize(w, h int) {
	s.w, s.h = w, h
	s.c = make([]cell, w*h)
	s.prev = nil
}

func (s *screen) clear() {
	for i := range s.c {
		s.c[i] = cell{' ', rText}
	}
}

func (s *screen) set(x, y int, r rune, st role) {
	if x >= 0 && y >= 0 && x < s.w && y < s.h {
		s.c[y*s.w+x] = cell{r, st}
	}
}

// safeRune replaces control and double-width runes so columns stay aligned.
func safeRune(r rune) rune {
	if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r >= 0x2e80 || r == utf8.RuneError {
		return '?'
	}
	return r
}

// text draws str at (x,y) clipped to maxw cells; returns the cells written.
func (s *screen) text(x, y int, str string, st role, maxw int) int {
	n := 0
	for _, r := range str {
		if n >= maxw {
			break
		}
		s.set(x+n, y, safeRune(r), st)
		n++
	}
	return n
}

func (s *screen) fill(x, y, w, h int, r rune, st role) {
	for j := y; j < y+h; j++ {
		for i := x; i < x+w; i++ {
			s.set(i, j, r, st)
		}
	}
}

// box draws a panel with the title embedded in the top border (btop style).
func (s *screen) box(x, y, w, h int, title, right string, focus bool) {
	if w < 4 || h < 2 {
		return
	}
	b := rBorder
	if focus {
		b = rBorderF
	}
	hz, vt := []rune(glyph.hz)[0], []rune(glyph.vt)[0]
	s.fill(x+1, y, w-2, 1, hz, b)
	s.fill(x+1, y+h-1, w-2, 1, hz, b)
	s.fill(x, y+1, 1, h-2, vt, b)
	s.fill(x+w-1, y+1, 1, h-2, vt, b)
	s.set(x, y, []rune(glyph.tl)[0], b)
	s.set(x+w-1, y, []rune(glyph.tr)[0], b)
	s.set(x, y+h-1, []rune(glyph.bl)[0], b)
	s.set(x+w-1, y+h-1, []rune(glyph.br)[0], b)
	if title != "" {
		n := s.text(x+2, y, " "+title+" ", rAccent, w-4)
		if right != "" {
			rw := utf8.RuneCountInString(right) + 2
			if 2+n+rw+2 <= w {
				s.text(x+w-2-rw, y, " "+right+" ", rText, rw)
			}
		}
	}
}

// flush renders only the lines that changed since the previous frame.
func (s *screen) flush() string {
	if s.prev == nil {
		s.prev = make([]string, s.h)
		for i := range s.prev {
			s.prev[i] = "\x00"
		}
	}
	var out strings.Builder
	var line strings.Builder
	for y := 0; y < s.h; y++ {
		line.Reset()
		cur := role(255)
		for x := 0; x < s.w; x++ {
			c := s.c[y*s.w+x]
			if c.s != cur {
				line.WriteString(palette[c.s])
				cur = c.s
			}
			line.WriteRune(c.r)
		}
		l := line.String()
		if l != s.prev[y] {
			fmt.Fprintf(&out, "\x1b[%d;1H%s", y+1, l)
			s.prev[y] = l
		}
	}
	return out.String()
}

/* ---------- widgets ---------- */

// meter draws a bar whose filled cells follow the gradient by position.
func (s *screen) meter(x, y, w int, pct float64) {
	if w <= 0 {
		return
	}
	on, off := []rune(glyph.meterOn)[0], []rune(glyph.meterOff)[0]
	filled := int(math.Round(math.Max(0, math.Min(100, pct)) / 100 * float64(w)))
	if pct > 0.5 && filled == 0 {
		filled = 1
	}
	for i := 0; i < w; i++ {
		if i < filled {
			s.set(x+i, y, on, grad(float64(i+1)/float64(w)*100))
		} else {
			s.set(x+i, y, off, rEmpty)
		}
	}
}

var dotBits = [2][4]int{{0x40, 0x04, 0x02, 0x01}, {0x80, 0x20, 0x10, 0x08}}

// graph draws a history right-aligned (newest on the right) scaled to maxV.
// Rich terminals get braille (2 samples x 4 levels per cell), the console half blocks.
func (s *screen) graph(x, y, w, h int, hist []float64, maxV float64) {
	if w <= 0 || h <= 0 || maxV <= 0 {
		return
	}
	perCol, levels := 1, 2
	if rich {
		perCol, levels = 2, 4
	}
	n := w * perCol
	val := func(i int) float64 { // i in [0,n)
		idx := len(hist) - n + i
		if idx < 0 {
			return -1
		}
		return hist[idx]
	}
	for c := 0; c < w; c++ {
		for row := 0; row < h; row++ {
			rb := h - 1 - row // row index from the bottom
			col := grad(float64(rb+1) / float64(h) * 100)
			if !rich {
				v := val(c)
				if v < 0 {
					continue
				}
				lv := int(math.Round(v / maxV * float64(h*levels)))
				if v > 0 && lv == 0 {
					lv = 1
				}
				switch {
				case lv >= rb*2+2:
					s.set(x+c, y+row, '█', col)
				case lv == rb*2+1:
					s.set(x+c, y+row, '▄', col)
				}
				continue
			}
			bits := 0
			for k := 0; k < 2; k++ {
				v := val(c*2 + k)
				if v < 0 {
					continue
				}
				lv := int(math.Round(v / maxV * float64(h*levels)))
				if v > 0 && lv == 0 {
					lv = 1
				}
				for d := 0; d < min(max(lv-rb*4, 0), 4); d++ {
					bits |= dotBits[k][d]
				}
			}
			if bits != 0 {
				s.set(x+c, y+row, rune(0x2800+bits), col)
			}
		}
	}
}

/* ---------- formatting ---------- */

func fit(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if c := utf8.RuneCountInString(s); c > n {
		r := []rune(s)
		return string(r[:n-1]) + "~"
	} else {
		return s + strings.Repeat(" ", n-c)
	}
}

func trunc(s string, n int) string { // like fit, without padding
	if utf8.RuneCountInString(s) > n {
		return fit(s, n)
	}
	return s
}

func fitLeft(s string, n int) string { // keeps the end: ~/long/path/tail
	if c := utf8.RuneCountInString(s); c > n && n > 1 {
		r := []rune(s)
		return "~" + string(r[c-n+1:])
	}
	return s
}

func bytesStr(n float64) string {
	u := []string{"B", "KB", "MB", "GB", "TB"}
	i := 0
	for n >= 1024 && i < len(u)-1 {
		n /= 1024
		i++
	}
	if i == 0 || n >= 100 {
		return fmt.Sprintf("%.0f %s", n, u[i])
	}
	return fmt.Sprintf("%.1f %s", n, u[i])
}

func durStr(s float64) string {
	d, h, m := int(s)/86400, int(s)%86400/3600, int(s)%3600/60
	switch {
	case d > 0:
		return fmt.Sprintf("%dd %dh", d, h)
	case h > 0:
		return fmt.Sprintf("%dh %dm", h, m)
	}
	return fmt.Sprintf("%dm", m)
}
