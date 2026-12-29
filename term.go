package main

import (
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"
	"unsafe"
)

const (
	enterScreen = "\x1b[?1049h\x1b[?25l\x1b[?1000h\x1b[?1006h\x1b[2J"
	leaveScreen = "\x1b[?1000l\x1b[?1006l\x1b[0m\x1b[?25h\x1b[?1049l"
)

func ioctl(fd, req uintptr, arg unsafe.Pointer) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg)); e != 0 {
		return e
	}
	return nil
}

func getTermios() (t syscall.Termios, err error) {
	err = ioctl(0, syscall.TCGETS, unsafe.Pointer(&t))
	return
}

func setTermios(t *syscall.Termios) { ioctl(0, syscall.TCSETS, unsafe.Pointer(t)) }

// rawFrom keeps ISIG so Ctrl+C still arrives as SIGINT.
func rawFrom(t syscall.Termios) syscall.Termios {
	t.Lflag &^= syscall.ECHO | syscall.ICANON | syscall.IEXTEN
	t.Iflag &^= syscall.IXON | syscall.ICRNL
	t.Cc[syscall.VMIN], t.Cc[syscall.VTIME] = 1, 0
	return t
}

func termSize() (w, h int) {
	var ws struct{ Row, Col, X, Y uint16 }
	if ioctl(1, syscall.TIOCGWINSZ, unsafe.Pointer(&ws)) != nil || ws.Col == 0 {
		return 80, 24
	}
	return int(ws.Col), int(ws.Row)
}

// inputReader reads stdin in a goroutine. pause() stops it from reading so an
// external program (the editor) gets every keystroke.
type inputReader struct {
	mu sync.Mutex
	ch chan []byte
}

func newInputReader() *inputReader {
	r := &inputReader{ch: make(chan []byte, 16)}
	go r.loop()
	return r
}

func (r *inputReader) pause()  { r.mu.Lock() }
func (r *inputReader) resume() { r.mu.Unlock() }

func (r *inputReader) loop() {
	buf := make([]byte, 512)
	for {
		r.mu.Lock()
		var fds syscall.FdSet
		fds.Bits[0] = 1 // fd 0
		tv := syscall.Timeval{Usec: 100000}
		n, err := syscall.Select(1, &fds, nil, nil, &tv)
		if err != nil && err != syscall.EINTR {
			r.mu.Unlock()
			close(r.ch)
			return
		}
		if n > 0 {
			m, err := syscall.Read(0, buf)
			if m > 0 {
				b := append([]byte(nil), buf[:m]...)
				r.mu.Unlock()
				r.ch <- b
				continue
			}
			if err != syscall.EINTR && err != syscall.EAGAIN {
				r.mu.Unlock()
				close(r.ch)
				return
			}
		}
		r.mu.Unlock()
	}
}

type key int

const (
	kRune key = iota
	kUp
	kDown
	kLeft
	kRight
	kPgUp
	kPgDn
	kHome
	kEnd
	kEnter
	kEsc
	kBack
	kTab
	kBackTab
	kDel
	kMouse
	kNone
)

type event struct {
	k      key
	r      rune
	mx, my int
	mb     int // 0 left, 2 right, 64 wheel up, 65 wheel down
}

func parseInput(b []byte) []event {
	var evs []event
	for i := 0; i < len(b); {
		c := b[i]
		switch {
		case c == 0x1b:
			if i+1 >= len(b) {
				evs = append(evs, event{k: kEsc})
				i++
				continue
			}
			if b[i+1] != '[' && b[i+1] != 'O' {
				evs = append(evs, event{k: kEsc})
				i++
				continue
			}
			j := i + 2
			if b[i+1] == '[' && j < len(b) && b[j] == '<' { // SGR mouse: ESC [ < b ; x ; y M|m
				k := j + 1
				for k < len(b) && b[k] != 'M' && b[k] != 'm' {
					k++
				}
				if k >= len(b) {
					return evs
				}
				p := strings.Split(string(b[j+1:k]), ";")
				if len(p) == 3 && b[k] == 'M' {
					btn, _ := strconv.Atoi(p[0])
					x, _ := strconv.Atoi(p[1])
					y, _ := strconv.Atoi(p[2])
					if btn&32 == 0 { // ignore motion
						evs = append(evs, event{k: kMouse, mb: btn, mx: x - 1, my: y - 1})
					}
				}
				i = k + 1
				continue
			}
			for j < len(b) && (b[j] < 0x40 || b[j] > 0x7e) {
				j++
			}
			if j >= len(b) {
				return evs
			}
			params, fin := string(b[i+2:j]), b[j]
			if b[i+1] == '[' && fin == '[' && j+1 < len(b) { // linux console F-keys: ESC [ [ A
				j++
				fin = 0
			}
			i = j + 1
			k := kNone
			switch fin {
			case 'A':
				k = kUp
			case 'B':
				k = kDown
			case 'C':
				k = kRight
			case 'D':
				k = kLeft
			case 'H':
				k = kHome
			case 'F':
				k = kEnd
			case 'Z':
				k = kBackTab
			case '~':
				switch params {
				case "1", "7":
					k = kHome
				case "4", "8":
					k = kEnd
				case "5":
					k = kPgUp
				case "6":
					k = kPgDn
				case "3":
					k = kDel
				}
			}
			if k != kNone {
				evs = append(evs, event{k: k})
			}
		case c == '\r' || c == '\n':
			evs = append(evs, event{k: kEnter})
			i++
		case c == 0x7f || c == 0x08:
			evs = append(evs, event{k: kBack})
			i++
		case c == '\t':
			evs = append(evs, event{k: kTab})
			i++
		case c < 0x20:
			evs = append(evs, event{k: kRune, r: rune(c)})
			i++
		default:
			r, n := utf8.DecodeRune(b[i:])
			evs = append(evs, event{k: kRune, r: r})
			i += n
		}
	}
	return evs
}
