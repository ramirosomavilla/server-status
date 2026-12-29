// status: retro terminal dashboard for a Docker host. No dependencies and no
// background work: everything is read from /proc, cgroups and the Docker socket
// while the program is open.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

var version = "dev"

const refresh = 2 * time.Second

const usage = `status — panel del servidor en la terminal

Uso: status            abre el panel (q para salir)
     status --version

Variables: STATUS_BASIC=1 fuerza el modo de 16 colores (consola).
Teclas: ? dentro del programa.`

type pager struct {
	title   string
	lines   []string
	top     int
	height  int
	follow  bool
	numbers bool
	reload  func() ([]string, error)
}

type confirmState struct {
	msg string
	yes func()
}

type promptState struct {
	label, value string
	ok           func(string)
}

type listArea struct {
	x, y, w, h, top, n int
	kind               int // 0 none, 1 docker, 2 files
}

type app struct {
	scr     screen
	col     *collector
	snap    *snapshot
	cpuHist []float64
	memHist []float64
	rxHist  []float64
	txHist  []float64
	tab     int
	in      *inputReader
	cooked  syscall.Termios
	raw     syscall.Termios
	results chan func()
	quit    bool

	dSel, dTop int
	sSel, sTop int
	sAll       bool // also show exited (oneshot) services
	dLogs      []string
	dLogsErr   string

	fs filesState

	pager    *pager
	help     bool
	confirm  *confirmState
	prompt   *promptState
	flashMsg string
	flashErr bool
	flashAt  time.Time

	tabHits   [][2]int
	list      listArea
	lastClick time.Time
	lastRow   int
}

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "-v", "--version":
			fmt.Println("status", version)
		default:
			fmt.Println(usage)
		}
		return
	}
	cooked, err := getTermios()
	if err != nil {
		fmt.Fprintln(os.Stderr, "status: necesita una terminal interactiva")
		os.Exit(1)
	}
	t := os.Getenv("TERM")
	initPalette(os.Getenv("STATUS_BASIC") == "" && t != "linux" && t != "dumb" && t != "vt100" && t != "")

	a := &app{col: newCollector(), cooked: cooked, raw: rawFrom(cooked), results: make(chan func(), 8)}
	a.fs.init()

	setTermios(&a.raw)
	os.Stdout.WriteString(enterScreen)
	defer func() {
		r := recover()
		setTermios(&a.cooked)
		os.Stdout.WriteString(leaveScreen)
		if r != nil {
			panic(r)
		}
	}()

	a.in = newInputReader()
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)

	a.scr.resize(termSize())
	time.Sleep(300 * time.Millisecond) // first CPU delta
	a.update()
	a.draw()
	tick := time.NewTicker(refresh)
	for !a.quit {
		select {
		case <-tick.C:
			a.update()
			a.draw()
		case <-winch:
			a.scr.resize(termSize())
			os.Stdout.WriteString("\x1b[2J")
			a.draw()
		case b, ok := <-a.in.ch:
			if !ok {
				return
			}
			for _, ev := range parseInput(b) {
				a.handle(ev)
			}
			a.draw()
		case f := <-a.results:
			f()
			a.draw()
		case <-quit:
			return
		}
	}
}

func pushHist(h []float64, v float64) []float64 {
	h = append(h, v)
	if len(h) > 600 {
		h = h[len(h)-600:]
	}
	return h
}

func (a *app) update() {
	a.snap = a.col.collect()
	a.cpuHist = pushHist(a.cpuHist, a.snap.cpu)
	if a.snap.memTotal > 0 {
		a.memHist = pushHist(a.memHist, float64(a.snap.memUsed)/float64(a.snap.memTotal)*100)
	}
	a.rxHist = pushHist(a.rxHist, a.snap.rx)
	a.txHist = pushHist(a.txHist, a.snap.tx)
	switch {
	case a.pager != nil:
		if a.pager.follow && a.pager.reload != nil {
			a.pagerReload()
		}
	case a.tab == 1:
		a.refreshLogs()
	case a.tab == 3:
		a.fs.reload()
	}
}

func (a *app) flash(msg string, isErr bool) {
	a.flashMsg, a.flashErr, a.flashAt = msg, isErr, time.Now()
}

func (a *app) setTab(t int) {
	a.tab, a.pager, a.help = t, nil, false
	a.col.svcEvery = 10 * time.Second
	switch t {
	case 1:
		a.refreshLogs()
	case 2:
		a.col.svcEvery = 0 // live while the tab is open
		a.col.svcAt = time.Time{}
		a.update()
	case 3:
		a.fs.reload()
	}
}

// runExternal hands the terminal to another program (the editor) and takes it back.
func (a *app) runExternal(cmd *exec.Cmd) error {
	a.in.pause()
	os.Stdout.WriteString(leaveScreen)
	setTermios(&a.cooked)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	signal.Ignore(syscall.SIGINT)
	err := cmd.Run()
	signal.Reset(syscall.SIGINT)
	setTermios(&a.raw)
	os.Stdout.WriteString(enterScreen)
	a.scr.prev = nil
	a.in.resume()
	return err
}

/* ---------- input ---------- */

func (a *app) handle(ev event) {
	if a.confirm != nil {
		if ev.k == kRune {
			switch ev.r {
			case 's', 'S', 'y', 'Y':
				c := a.confirm
				a.confirm = nil
				c.yes()
			case 'n', 'N', 'q':
				a.confirm = nil
			}
		} else if ev.k == kEsc {
			a.confirm = nil
		}
		return
	}
	if a.prompt != nil {
		p := a.prompt
		switch ev.k {
		case kEnter:
			a.prompt = nil
			p.ok(p.value)
		case kEsc:
			a.prompt = nil
		case kBack:
			if r := []rune(p.value); len(r) > 0 {
				p.value = string(r[:len(r)-1])
			}
		case kRune:
			if ev.r >= 0x20 {
				p.value += string(ev.r)
			}
		}
		return
	}
	if a.help {
		a.help = false
		return
	}
	if ev.k == kMouse {
		a.mouse(ev)
		return
	}
	if a.pager != nil {
		a.pagerKey(ev)
		return
	}
	switch {
	case ev.k == kRune && (ev.r == 'q' || ev.r == 'Q'):
		a.quit = true
		return
	case ev.k == kRune && ev.r == '?':
		a.help = true
		return
	case ev.k == kRune && ev.r >= '1' && ev.r <= '4':
		a.setTab(int(ev.r - '1'))
		return
	case ev.k == kTab:
		a.setTab((a.tab + 1) % 4)
		return
	case ev.k == kBackTab:
		a.setTab((a.tab + 3) % 4)
		return
	}
	switch a.tab {
	case 1:
		a.dockerKey(ev)
	case 2:
		a.servicesKey(ev)
	case 3:
		a.filesKey(ev)
	}
}

func (a *app) mouse(ev event) {
	if ev.my == 0 && ev.mb == 0 {
		for i, h := range a.tabHits {
			if ev.mx >= h[0] && ev.mx < h[1] {
				a.setTab(i)
			}
		}
		return
	}
	if a.pager != nil {
		switch ev.mb {
		case 64:
			a.pager.top -= 3
			a.pager.follow = false
		case 65:
			a.pager.top += 3
		}
		return
	}
	l := a.list
	if l.kind == 0 {
		return
	}
	switch ev.mb {
	case 64:
		a.moveSel(-3)
	case 65:
		a.moveSel(3)
	case 0:
		if ev.mx < l.x || ev.mx >= l.x+l.w || ev.my < l.y || ev.my >= l.y+l.h {
			return
		}
		row := l.top + ev.my - l.y
		if row >= l.n {
			return
		}
		double := row == a.lastRow && time.Since(a.lastClick) < 450*time.Millisecond
		a.setSel(row)
		a.lastClick, a.lastRow = time.Now(), row
		if double {
			a.lastClick = time.Time{}
			a.activate()
		}
	}
}

func (a *app) moveSel(d int) {
	switch a.tab {
	case 1:
		a.setSel(a.dSel + d)
	case 2:
		a.setSel(a.sSel + d)
	case 3:
		a.setSel(a.fs.sel + d)
	}
}

func (a *app) setSel(i int) {
	switch a.tab {
	case 1:
		n := len(a.containers())
		i = min(max(i, 0), max(n-1, 0))
		if i != a.dSel {
			a.dSel = i
			a.refreshLogs()
		}
	case 2:
		a.sSel = min(max(i, 0), max(len(a.visibleServices())-1, 0))
	case 3:
		a.fs.sel = min(max(i, 0), max(len(a.fs.vis)-1, 0))
	}
}

func (a *app) activate() {
	switch a.tab {
	case 1:
		a.openLogs()
	case 2:
		a.openServiceLogs()
	case 3:
		a.openEntry()
	}
}

/* ---------- pager ---------- */

func (a *app) openPager(title string, lines []string, reload func() ([]string, error)) {
	a.pager = &pager{title: title, lines: lines, reload: reload, follow: reload != nil, numbers: reload == nil}
	if reload != nil {
		a.pagerReload()
	}
}

func (a *app) pagerReload() {
	lines, err := a.pager.reload()
	if err != nil {
		a.flash(err.Error(), true)
		return
	}
	a.pager.lines = lines
}

func (a *app) pagerKey(ev event) {
	p := a.pager
	page := max(p.height-1, 1)
	switch {
	case ev.k == kUp || ev.k == kRune && ev.r == 'k':
		p.top--
		p.follow = false
	case ev.k == kDown || ev.k == kRune && ev.r == 'j':
		p.top++
	case ev.k == kPgUp || ev.k == kRune && ev.r == 'b':
		p.top -= page
		p.follow = false
	case ev.k == kPgDn || ev.k == kRune && ev.r == ' ':
		p.top += page
	case ev.k == kHome || ev.k == kRune && ev.r == 'g':
		p.top = 0
		p.follow = false
	case ev.k == kEnd || ev.k == kRune && ev.r == 'G':
		p.top = 1 << 30
		p.follow = p.reload != nil
	case ev.k == kRune && ev.r == 'f' && p.reload != nil:
		p.follow = !p.follow
	case ev.k == kEsc || ev.k == kLeft || ev.k == kBack || ev.k == kRune && (ev.r == 'q' || ev.r == 'h'):
		a.pager = nil
	case ev.k == kRune && ev.r == '?':
		a.help = true
	}
}

/* ---------- drawing ---------- */

func (a *app) draw() {
	s := &a.scr
	s.clear()
	if s.w < 40 || s.h < 10 {
		s.text(0, 0, "Agrandá la ventana (mín. 40x10)", rAccent, s.w)
		os.Stdout.WriteString(s.flush())
		return
	}
	a.drawHeader()
	a.list = listArea{}
	x, y, w, h := 0, 1, s.w, s.h-2
	switch {
	case a.pager != nil:
		a.drawPager(x, y, w, h)
	case a.tab == 0:
		a.drawOverview(x, y, w, h)
	case a.tab == 1:
		a.drawDocker(x, y, w, h)
	case a.tab == 2:
		a.drawServices(x, y, w, h)
	case a.tab == 3:
		a.drawFiles(x, y, w, h)
	}
	if a.help {
		a.drawHelp()
	}
	a.drawFooter()
	os.Stdout.WriteString(s.flush())
}

func (a *app) drawHeader() {
	s := &a.scr
	x := s.text(0, 0, " "+glyph.dot+" status ", rAccent, s.w) + 1
	a.tabHits = a.tabHits[:0]
	for i, t := range []string{"Resumen", "Docker", "Servicios", "Archivos"} {
		st := rDim
		if i == a.tab && a.pager == nil {
			st = rKey
		}
		start := x
		x += s.text(x, 0, fmt.Sprintf(" %d %s ", i+1, t), st, s.w-x) + 1
		a.tabHits = append(a.tabHits, [2]int{start, x - 1})
	}
	if a.snap == nil {
		return
	}
	now := time.Now().Format("15:04")
	for _, right := range []string{
		fmt.Sprintf("%s · encendido %s · %s ", a.snap.hostname, durStr(a.snap.uptime), now),
		fmt.Sprintf("%s · %s ", a.snap.hostname, now),
		now + " ",
	} {
		if rw := len([]rune(right)); x+rw < s.w {
			s.text(s.w-rw, 0, right, rDim, rw)
			break
		}
	}
}

type hint struct{ k, d string }

func (a *app) hints() []hint {
	ud, lr := "↑↓", "←"
	if !rich {
		ud, lr = "^v", "<-"
	}
	if a.pager != nil {
		h := []hint{{ud, "mover"}, {"PgUp/PgDn", "página"}, {"g/G", "inicio/fin"}}
		if a.pager.reload != nil {
			h = append(h, hint{"f", "seguir"})
		}
		return append(h, hint{"q", "volver"})
	}
	switch a.tab {
	case 1:
		return []hint{{ud, "elegir"}, {"Enter", "logs"}, {"r", "reiniciar"}, {"s", "iniciar/detener"}, {"Tab", "pestaña"}, {"?", "ayuda"}, {"q", "salir"}}
	case 2:
		return []hint{{ud, "elegir"}, {"Enter", "logs"}, {"r", "reiniciar"}, {"s", "iniciar/detener"}, {"a", "todos/activos"}, {"?", "ayuda"}, {"q", "salir"}}
	case 3:
		return []hint{{ud, "elegir"}, {"Enter", "abrir"}, {lr, "subir"}, {"e", "editar"}, {"n", "carpeta"}, {"r", "renombrar"}, {"d", "borrar"}, {"/", "filtrar"}, {".", "ocultos"}, {"?", "ayuda"}, {"q", "salir"}}
	}
	return []hint{{"1-4", "pestañas"}, {"Tab", "siguiente"}, {"?", "ayuda"}, {"q", "salir"}}
}

func (a *app) drawFooter() {
	s := &a.scr
	y := s.h - 1
	if a.confirm != nil {
		x := s.text(1, y, a.confirm.msg+" ", rAccent, s.w-1) + 1
		x += s.text(x, y, " s ", rKey, s.w-x)
		x += s.text(x, y, " sí  ", rDim, s.w-x)
		x += s.text(x, y, " n ", rKey, s.w-x)
		s.text(x, y, " no", rDim, s.w-x)
		return
	}
	if a.prompt != nil {
		x := s.text(1, y, a.prompt.label+": ", rAccent, s.w-1) + 1
		val := fitLeft(a.prompt.value, s.w-x-28)
		x += s.text(x, y, val, rText, s.w-x)
		s.set(x, y, '_', rAccent)
		s.text(s.w-26, y, " Enter ", rKey, 7)
		s.text(s.w-19, y, " ok  ", rDim, 5)
		s.text(s.w-13, y, " Esc ", rKey, 5)
		s.text(s.w-8, y, " cancelar", rDim, 8)
		return
	}
	flash := ""
	if a.flashMsg != "" && time.Since(a.flashAt) < 5*time.Second {
		flash = " " + a.flashMsg + " "
	}
	limit := s.w - len([]rune(flash)) - 1
	x := 1
	for _, h := range a.hints() {
		need := len([]rune(h.k)) + len([]rune(h.d)) + 4
		if x+need > limit {
			break
		}
		x += s.text(x, y, " "+h.k+" ", rKey, s.w-x)
		x += s.text(x, y, " "+h.d+" ", rDim, s.w-x)
	}
	if flash != "" {
		st := rAccent
		if a.flashErr {
			st = rCrit
		}
		fw := min(len([]rune(flash)), s.w-x)
		s.text(s.w-fw, y, flash, st, fw)
	}
}

func (a *app) drawPager(x, y, w, h int) {
	s, p := &a.scr, a.pager
	right := fmt.Sprintf("%d líneas", len(p.lines))
	if p.reload != nil && p.follow {
		right += " · siguiendo"
	}
	s.box(x, y, w, h, p.title, right, true)
	ih, iw := h-2, w-4
	p.height = ih
	maxTop := max(0, len(p.lines)-ih)
	if p.follow {
		p.top = maxTop
	}
	p.top = min(max(p.top, 0), maxTop)
	gut := 0
	if p.numbers {
		gut = len(strconv.Itoa(len(p.lines))) + 1
	}
	if len(p.lines) == 0 {
		s.text(x+2, y+1, "(vacío)", rDim, iw)
	}
	for i := 0; i < ih && p.top+i < len(p.lines); i++ {
		if gut > 0 {
			s.text(x+2, y+1+i, fmt.Sprintf("%*d ", gut-1, p.top+i+1), rDim, gut)
		}
		s.text(x+2+gut, y+1+i, p.lines[p.top+i], rText, iw-gut)
	}
	if maxTop > 0 {
		pos := y + 1 + int(float64(p.top)/float64(maxTop)*float64(ih-1))
		s.set(x+w-1, pos, '█', rAccent)
	}
}

func (a *app) drawHelp() {
	s := &a.scr
	ud, lr, rt := "↑↓", "←", "→"
	if !rich {
		ud, lr, rt = "^v", "<-", "->"
	}
	lines := [][2]string{
		{"GENERAL", ""},
		{"1-4 / Tab", "cambiar de pestaña (o clic en la pestaña)"},
		{"?", "esta ayuda"},
		{"q", "salir a la consola"},
		{"", ""},
		{"DOCKER", ""},
		{ud + " / clic", "elegir contenedor (abajo se ven sus logs)"},
		{"Enter / doble clic", "logs en pantalla completa"},
		{"r", "reiniciar contenedor"},
		{"s", "iniciar / detener"},
		{"", ""},
		{"SERVICIOS", ""},
		{ud + " · Enter", "elegir · ver su journal (logs)"},
		{"r · s · a", "reiniciar · iniciar/detener (sudo) · ver todos"},
		{"", ""},
		{"ARCHIVOS", ""},
		{"Enter / " + rt + " / doble clic", "abrir carpeta o ver archivo"},
		{lr + " / Backspace", "carpeta superior"},
		{"e", "editar con " + editor()},
		{"n · r · d", "nueva carpeta · renombrar · borrar"},
		{"/ · Esc", "filtrar · quitar filtro"},
		{". · ~", "mostrar ocultos · ir a tu carpeta"},
		{"", ""},
		{"VISOR", ""},
		{ud + " PgUp PgDn g G", "desplazarse · f: seguir logs · q: volver"},
	}
	w := min(80, s.w-4)
	h := min(len(lines)+2, s.h-2)
	x, y := (s.w-w)/2, max(1, (s.h-h)/2)
	s.fill(x, y, w, h, ' ', rText)
	s.box(x, y, w, h, "ayuda", "cualquier tecla cierra", true)
	for i, l := range lines {
		if i >= h-2 {
			break
		}
		if l[1] == "" {
			s.text(x+2, y+1+i, l[0], rAccent, w-4)
			continue
		}
		s.text(x+4, y+1+i, l[0], rText, 22)
		s.text(x+27, y+1+i, l[1], rDim, w-29)
	}
}

func editor() string {
	for _, k := range []string{"VISUAL", "EDITOR"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return "nano"
}
