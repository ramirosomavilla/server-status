package main

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

func scrollTop(sel, top, h, n int) int {
	if sel < top {
		top = sel
	}
	if sel >= top+h {
		top = sel - h + 1
	}
	return min(max(top, 0), max(0, n-h))
}

func pctStr(p float64) string { return fmt.Sprintf("%5.1f%%", p) }

/* ---------- overview ---------- */

func (a *app) drawOverview(x, y, w, h int) {
	s := a.snap
	if w >= 90 {
		midH := min(max(len(s.disks)+2, 6), 8)
		sumH := max(len(s.containers), 1) + 2
		if len(s.svcFailed) > 0 {
			sumH++
		}
		sumH = min(sumH, h/3)
		topH := max(h-midH-sumH, 6) // graphs get the spare height
		lw := w * 58 / 100
		a.drawCPU(x, y, lw, topH)
		a.drawMem(x+lw, y, w-lw, topH)
		a.drawDisks(x, y+topH, lw, midH)
		a.drawNet(x+lw, y+topH, w-lw, midH)
		if r := h - topH - midH; r >= 3 {
			a.drawSummary(x, y+topH+midH, w, r)
		}
		return
	}
	// narrow: stack by priority
	cpuH := min(max(h*30/100, 4), 9)
	a.drawCPU(x, y, w, cpuH)
	y += cpuH
	memH := 5
	if s.swapTotal == 0 {
		memH = 4
	}
	a.drawMem(x, y, w, memH)
	y += memH
	if dh := len(s.disks) + 2; y+dh <= 1+h {
		a.drawDisks(x, y, w, dh)
		y += dh
	}
	if r := 1 + h - y; r >= 3 {
		a.drawSummary(x, y, w, r)
	}
}

func (a *app) drawCPU(x, y, w, h int) {
	s, sc := a.snap, &a.scr
	right := ""
	if s.temp > 0 {
		right = fmt.Sprintf("%.0f°C", s.temp)
	}
	sc.box(x, y, w, h, "cpu", right, false)
	ix, iy, iw, ih := x+2, y+1, w-4, h-2
	if ih < 1 {
		return
	}
	sc.text(ix, iy, "total", rDim, 6)
	sc.meter(ix+6, iy, iw-14, s.cpu)
	sc.text(ix+iw-7, iy, pctStr(s.cpu), grad(s.cpu), 7)
	row := iy + 1
	if n := len(s.cores); n > 1 && ih >= 5 && iw/n >= 12 {
		per := iw / n
		for i, c := range s.cores {
			cx := ix + i*per
			sc.text(cx, row, fmt.Sprintf("n%d", i), rDim, 3)
			sc.meter(cx+3, row, per-9, c)
			sc.text(cx+per-6, row, fmt.Sprintf("%3.0f%%", c), grad(c), 4)
		}
		row++
	}
	if ih < 2 {
		return
	}
	bottom := iy + ih - 1
	sc.text(ix, bottom, fmt.Sprintf("carga %.2f %.2f %.2f · %d núcleos · %d procesos",
		s.load[0], s.load[1], s.load[2], max(len(s.cores), 1), s.procs), rDim, iw)
	sc.graph(ix, row, iw, bottom-row, a.cpuHist, 100)
}

func (a *app) drawMem(x, y, w, h int) {
	s, sc := a.snap, &a.scr
	sc.box(x, y, w, h, "memoria", bytesStr(float64(s.memTotal)), false)
	ix, iy, iw, ih := x+2, y+1, w-4, h-2
	if ih < 1 {
		return
	}
	mp := 0.0
	if s.memTotal > 0 {
		mp = float64(s.memUsed) / float64(s.memTotal) * 100
	}
	sc.text(ix, iy, "ram", rDim, 5)
	sc.meter(ix+5, iy, iw-13, mp)
	sc.text(ix+iw-7, iy, pctStr(mp), grad(mp), 7)
	row := iy + 1
	if ih >= 2 {
		sc.text(ix, row, fmt.Sprintf("en uso %s · caché %s", bytesStr(float64(s.memUsed)), bytesStr(float64(s.memCache))), rDim, iw)
		row++
	}
	if s.swapTotal > 0 && ih >= 3 {
		sp := float64(s.swapUsed) / float64(s.swapTotal) * 100
		sc.text(ix, row, "swap", rDim, 5)
		sc.meter(ix+5, row, iw-13, sp)
		sc.text(ix+iw-7, row, pctStr(sp), grad(sp), 7)
		row++
	}
	sc.graph(ix, row, iw, iy+ih-row, a.memHist, 100)
}

func (a *app) drawDisks(x, y, w, h int) {
	s, sc := a.snap, &a.scr
	sc.box(x, y, w, h, "discos", "", false)
	ix, iy, iw := x+2, y+1, w-4
	for i, d := range s.disks {
		if i >= h-2 {
			break
		}
		total := d.used + d.avail
		p := 0.0
		if total > 0 {
			p = float64(d.used) / float64(total) * 100
		}
		size := fmt.Sprintf("%s / %s", bytesStr(float64(d.used)), bytesStr(float64(total)))
		sw := min(len(size)+1, iw/3)
		mw := iw - 10 - 7 - sw
		sc.text(ix, iy+i, fit(d.mount, 9), rText, 9)
		sc.meter(ix+10, iy+i, mw, p)
		sc.text(ix+10+mw, iy+i, pctStr(p), grad(p), 7)
		sc.text(ix+iw-sw+1, iy+i, size, rDim, sw-1)
	}
	if len(s.disks) == 0 {
		sc.text(ix, iy, "sin datos", rDim, iw)
	}
}

func (a *app) drawNet(x, y, w, h int) {
	s, sc := a.snap, &a.scr
	sc.box(x, y, w, h, "red", "", false)
	ix, iy, iw, ih := x+2, y+1, w-4, h-2
	maxV := 1024.0
	for _, v := range append(a.rxHist, a.txHist...) {
		maxV = max(maxV, v)
	}
	line := func(row int, arrow, label string, v float64) {
		n := sc.text(ix, row, arrow+" "+label+" ", rDim, iw)
		sc.text(ix+n, row, bytesStr(v)+"/s", rAccent, iw-n)
	}
	if ih < 4 {
		line(iy, glyph.down, "entrada", s.rx)
		if ih >= 2 {
			line(iy+1, glyph.up, "salida ", s.tx)
		}
		return
	}
	half := ih / 2
	line(iy, glyph.down, "entrada", s.rx)
	sc.graph(ix, iy+1, iw, half-1, a.rxHist, maxV)
	line(iy+half, glyph.up, "salida ", s.tx)
	sc.graph(ix, iy+half+1, iw, ih-half-1, a.txHist, maxV)
}

func badge(state, status string) (string, role) {
	switch state {
	case "running":
		if strings.Contains(status, "unhealthy") {
			return "SICK", rWarn
		}
		return " UP ", rAccent
	case "paused", "restarting", "created":
		return "WAIT", rWarn
	}
	return "DOWN", rCrit
}

func (a *app) drawSummary(x, y, w, h int) {
	s, sc := a.snap, &a.scr
	run := 0
	for _, c := range s.containers {
		if c.state == "running" {
			run++
		}
	}
	svc := fmt.Sprintf("servicios: %d corriendo · %d con error", s.svcActive, len(s.svcFailed))
	sc.box(x, y, w, h, fmt.Sprintf("contenedores %d/%d", run, len(s.containers)), svc, false)
	ix, iy, iw, ih := x+2, y+1, w-4, h-2
	rows := ih
	if len(s.svcFailed) > 0 {
		rows--
		sc.text(ix, iy+ih-1, "servicios con error: "+strings.Join(s.svcFailed, ", "), rCrit, iw)
	}
	if s.dockerErr != "" {
		sc.text(ix, iy, s.dockerErr, rWarn, iw)
		return
	}
	nameW := 10
	for _, c := range s.containers {
		nameW = max(nameW, utf8.RuneCountInString(c.name))
	}
	nameW = min(nameW, 26)
	for i, c := range s.containers {
		if i >= rows {
			break
		}
		if i == rows-1 && len(s.containers) > rows {
			sc.text(ix, iy+i, fmt.Sprintf("... y %d más (pestaña 2)", len(s.containers)-i), rDim, iw)
			break
		}
		b, st := badge(c.state, c.status)
		cx := ix + sc.text(ix, iy+i, b, st, 4) + 1
		cx += sc.text(cx, iy+i, fit(c.name, nameW), rText, nameW) + 1
		if c.hasStats && iw > nameW+40 {
			sc.meter(cx, iy+i, 10, c.cpu)
			sc.text(cx+10, iy+i, pctStr(c.cpu), grad(c.cpu), 7)
			sc.text(cx+18, iy+i, fmt.Sprintf("%9s", bytesStr(float64(c.mem))), rText, 9)
			cx += 29
		}
		sc.text(cx, iy+i, c.status, rDim, ix+iw-cx)
	}
}

/* ---------- docker ---------- */

func (a *app) containers() []container {
	if a.snap == nil {
		return nil
	}
	return a.snap.containers
}

func (a *app) selContainer() *container {
	cs := a.containers()
	if len(cs) == 0 {
		return nil
	}
	a.dSel = min(max(a.dSel, 0), len(cs)-1)
	return &cs[a.dSel]
}

func (a *app) refreshLogs() {
	c := a.selContainer()
	if c == nil {
		a.dLogs, a.dLogsErr = nil, ""
		return
	}
	a.dLogs, a.dLogsErr = nil, ""
	lines, err := a.col.dockerLogs(c.id, 200)
	if err != nil {
		a.dLogsErr = err.Error()
		return
	}
	a.dLogs = lines
}

func (a *app) openLogs() {
	c := a.selContainer()
	if c == nil {
		return
	}
	id := c.id
	a.openPager("logs · "+c.name, nil, func() ([]string, error) { return a.col.dockerLogs(id, 3000) })
}

func (a *app) dockerKey(ev event) {
	c := a.selContainer()
	switch {
	case ev.k == kUp || ev.k == kRune && ev.r == 'k':
		a.moveSel(-1)
	case ev.k == kDown || ev.k == kRune && ev.r == 'j':
		a.moveSel(1)
	case ev.k == kHome:
		a.setSel(0)
	case ev.k == kEnd:
		a.setSel(1 << 30)
	case c == nil:
	case ev.k == kEnter || ev.k == kRight || ev.k == kRune && ev.r == 'l':
		a.openLogs()
	case ev.k == kRune && ev.r == 'r':
		cc := *c
		a.confirm = &confirmState{"¿Reiniciar " + cc.name + "?", func() { a.dockerDo(cc, "restart", "Reiniciando") }}
	case ev.k == kRune && ev.r == 's':
		cc := *c
		if cc.state == "running" {
			a.confirm = &confirmState{"¿Detener " + cc.name + "?", func() { a.dockerDo(cc, "stop", "Deteniendo") }}
		} else {
			a.dockerDo(cc, "start", "Iniciando")
		}
	}
}

func (a *app) dockerDo(c container, action, verb string) {
	a.flash(verb+" "+c.name+"…", false)
	go func() {
		err := a.col.dockerAction(c.id, action)
		a.results <- func() {
			if err != nil {
				a.flash(c.name+": "+err.Error(), true)
			} else {
				a.flash(c.name+": listo", false)
			}
			a.update()
		}
	}()
}

func (a *app) drawDocker(x, y, w, h int) {
	s, sc := a.snap, &a.scr
	cs := s.containers
	run := 0
	for _, c := range cs {
		if c.state == "running" {
			run++
		}
	}
	listH := h
	if h >= 14 {
		listH = min(max(len(cs)+3, 6), h*55/100)
	}
	sc.box(x, y, w, listH, "contenedores", fmt.Sprintf("%d/%d corriendo", run, len(cs)), true)
	ix, iy, iw, ih := x+2, y+1, w-4, listH-2
	switch {
	case s.dockerErr != "":
		sc.text(ix, iy, s.dockerErr, rWarn, iw)
	case len(cs) == 0:
		sc.text(ix, iy, "no hay contenedores", rDim, iw)
	default:
		a.selContainer()
		nameW := 8
		for _, c := range cs {
			nameW = max(nameW, utf8.RuneCountInString(c.name))
		}
		nameW = min(nameW, 26)
		wide := iw >= nameW+70
		hdr := fmt.Sprintf("%-4s %s %-17s %9s  ", "", fit("NOMBRE", nameW), "CPU", "RAM")
		if wide {
			hdr += fmt.Sprintf("%s %s ", fit("PUERTOS", 12), fit("PROYECTO", 10))
		}
		sc.text(ix, iy, hdr+"ESTADO", rDim, iw)
		rows := ih - 1
		a.dTop = scrollTop(a.dSel, a.dTop, rows, len(cs))
		a.list = listArea{x: ix, y: iy + 1, w: iw, h: rows, top: a.dTop, n: len(cs), kind: 1}
		for r := 0; r < rows && a.dTop+r < len(cs); r++ {
			i := a.dTop + r
			c, ry := cs[i], iy+1+r
			sel := i == a.dSel
			txt, dim := rText, rDim
			if sel {
				sc.fill(ix-1, ry, iw+2, 1, ' ', rKey)
				txt, dim = rKey, rKey
			}
			b, st := badge(c.state, c.status)
			if sel {
				st = rKey
			}
			cx := ix + sc.text(ix, ry, b, st, 4) + 1
			cx += sc.text(cx, ry, fit(c.name, nameW), txt, nameW) + 1
			if c.hasStats {
				sc.meter(cx, ry, 10, c.cpu)
				pr := grad(c.cpu)
				if sel {
					pr = rKey
				}
				sc.text(cx+10, ry, pctStr(c.cpu), pr, 7)
				sc.text(cx+18, ry, fmt.Sprintf("%9s", bytesStr(float64(c.mem))), txt, 9)
			} else {
				sc.text(cx, ry, fmt.Sprintf("%-17s %9s", "—", "—"), dim, 27)
			}
			cx += 29
			if wide {
				ports := "—"
				if len(c.ports) > 0 {
					ports = strings.Join(c.ports, ",")
				}
				cx += sc.text(cx, ry, fit(ports, 12), txt, 12) + 1
				proj := c.project
				if proj == "" {
					proj = "—"
				}
				cx += sc.text(cx, ry, fit(proj, 10), dim, 10) + 1
			}
			sc.text(cx, ry, c.status, dim, ix+iw-cx)
		}
	}
	if listH == h {
		return
	}
	// lazydocker-style: live logs of the selected container below the list
	ly, lh := y+listH, h-listH
	c := a.selContainer()
	title, right := "logs", ""
	if c != nil {
		img := c.image
		if strings.HasPrefix(img, "sha256:") {
			img = img[7:19]
		}
		title, right = "logs · "+c.name, img
	}
	sc.box(x, ly, w, lh, title, right, false)
	iy, ih = ly+1, lh-2
	switch {
	case a.dLogsErr != "":
		sc.text(ix, iy, a.dLogsErr, rWarn, iw)
	case len(a.dLogs) == 0:
		sc.text(ix, iy, "(sin logs)", rDim, iw)
	default:
		start := max(0, len(a.dLogs)-ih)
		for i, l := range a.dLogs[start:] {
			sc.text(ix, iy+i, l, rText, iw)
		}
	}
}

/* ---------- services ---------- */

func (a *app) visibleServices() []service {
	if a.snap == nil {
		return nil
	}
	if a.sAll {
		return a.snap.services
	}
	var out []service
	for _, s := range a.snap.services {
		if s.sub == "running" || s.active == "failed" || s.active == "activating" || s.active == "reloading" {
			out = append(out, s)
		}
	}
	return out
}

func (a *app) selService() *service {
	vs := a.visibleServices()
	if len(vs) == 0 {
		return nil
	}
	a.sSel = min(max(a.sSel, 0), len(vs)-1)
	return &vs[a.sSel]
}

func (a *app) openServiceLogs() {
	sv := a.selService()
	if sv == nil {
		return
	}
	name := sv.name
	a.openPager("journal · "+name, nil, func() ([]string, error) { return a.col.serviceLogs(name, 2000) })
}

func (a *app) servicesKey(ev event) {
	sv := a.selService()
	switch {
	case ev.k == kUp || ev.k == kRune && ev.r == 'k':
		a.moveSel(-1)
	case ev.k == kDown || ev.k == kRune && ev.r == 'j':
		a.moveSel(1)
	case ev.k == kHome:
		a.setSel(0)
	case ev.k == kEnd:
		a.setSel(1 << 30)
	case ev.k == kRune && ev.r == 'a':
		a.sAll = !a.sAll
		a.sSel, a.sTop = 0, 0
	case sv == nil:
	case ev.k == kEnter || ev.k == kRight || ev.k == kRune && ev.r == 'l':
		a.openServiceLogs()
	case ev.k == kRune && ev.r == 'r':
		name := sv.name
		a.confirm = &confirmState{"¿Reiniciar el servicio " + name + "?", func() { a.serviceDo(name, "restart", "Reiniciando") }}
	case ev.k == kRune && ev.r == 's':
		name := sv.name
		if sv.active == "active" {
			a.confirm = &confirmState{"¿Detener el servicio " + name + "?", func() { a.serviceDo(name, "stop", "Deteniendo") }}
		} else {
			a.serviceDo(name, "start", "Iniciando")
		}
	}
}

func (a *app) serviceDo(name, action, verb string) {
	a.flash(verb+" "+name+"…", false)
	go func() {
		err := serviceAction(name, action)
		a.results <- func() {
			if err != nil {
				a.flash(name+": "+err.Error(), true)
			} else {
				a.flash(name+": listo", false)
			}
			a.col.svcAt = a.col.svcAt.AddDate(-1, 0, 0) // force a refresh
			a.update()
		}
	}()
}

func svcBadge(s service) (string, role) {
	switch {
	case s.active == "failed":
		return "FAIL", rCrit
	case s.sub == "running":
		return " UP ", rAccent
	case s.active == "activating" || s.active == "reloading" || s.active == "deactivating":
		return "WAIT", rWarn
	case s.active == "active":
		return "DONE", rDim
	}
	return "OFF ", rDim
}

func (a *app) drawServices(x, y, w, h int) {
	s, sc := a.snap, &a.scr
	vs := a.visibleServices()
	mode := "solo activos · a: ver todos"
	if a.sAll {
		mode = "todos · a: solo activos"
	}
	listH := h
	if h >= 16 {
		listH = h - 7
	}
	sc.box(x, y, w, listH, fmt.Sprintf("servicios %d corriendo · %d con error", s.svcActive, len(s.svcFailed)), mode, true)
	ix, iy, iw, ih := x+2, y+1, w-4, listH-2
	if s.svcErr != "" {
		sc.text(ix, iy, s.svcErr, rWarn, iw)
		return
	}
	nameW := 12
	for _, v := range vs {
		nameW = max(nameW, utf8.RuneCountInString(v.name))
	}
	nameW = min(nameW, 30)
	wide := iw >= nameW+75
	hdr := fmt.Sprintf("%-4s %s %-17s %9s %10s %7s ", "", fit("SERVICIO", nameW), "CPU", "RAM", "ACTIVO", "PID")
	if wide {
		hdr += fmt.Sprintf("%5s ", "TAREAS")
	}
	sc.text(ix, iy, hdr+"DESCRIPCIÓN", rDim, iw)
	rows := ih - 1
	a.sSel = min(max(a.sSel, 0), max(len(vs)-1, 0))
	a.sTop = scrollTop(a.sSel, a.sTop, rows, len(vs))
	a.list = listArea{x: ix, y: iy + 1, w: iw, h: rows, top: a.sTop, n: len(vs), kind: 2}
	for r := 0; r < rows && a.sTop+r < len(vs); r++ {
		i := a.sTop + r
		v, ry := vs[i], iy+1+r
		sel := i == a.sSel
		txt, dim := rText, rDim
		if sel {
			sc.fill(ix-1, ry, iw+2, 1, ' ', rKey)
			txt, dim = rKey, rKey
		}
		b, st := svcBadge(v)
		if sel {
			st = rKey
		}
		cx := ix + sc.text(ix, ry, b, st, 4) + 1
		cx += sc.text(cx, ry, fit(v.name, nameW), txt, nameW) + 1
		if v.cpuKnown && v.sub == "running" {
			sc.meter(cx, ry, 10, v.cpu)
			pr := grad(v.cpu)
			if sel {
				pr = rKey
			}
			sc.text(cx+10, ry, pctStr(v.cpu), pr, 7)
		} else {
			sc.text(cx, ry, fmt.Sprintf("%-17s", "—"), dim, 17)
		}
		cx += 18
		mem, since, pid := "—", "—", "—"
		if v.mem > 0 {
			mem = bytesStr(float64(v.mem))
		}
		if v.since > 0 {
			since = durStr(v.since)
		}
		if v.pid > 0 {
			pid = fmt.Sprint(v.pid)
		}
		cx += sc.text(cx, ry, fmt.Sprintf("%9s %10s %7s ", mem, since, pid), txt, 29)
		if wide {
			t := "—"
			if v.tasks > 0 {
				t = fmt.Sprint(v.tasks)
			}
			cx += sc.text(cx, ry, fmt.Sprintf("%6s ", t), dim, 7)
		}
		sc.text(cx, ry, v.desc, dim, ix+iw-cx)
	}
	if len(vs) == 0 {
		sc.text(ix, iy+1, "nada para mostrar", rDim, iw)
	}
	if listH == h {
		return
	}
	// detail of the selected service
	dy, dh := y+listH, h-listH
	sv := a.selService()
	if sv == nil {
		sc.box(x, dy, w, dh, "detalle", "", false)
		return
	}
	sc.box(x, dy, w, dh, sv.name, "Enter: journal", false)
	ix, iy, iw = x+2, dy+1, w-4
	kv := [][2]string{
		{"descripción", sv.desc},
		{"estado", sv.active + " · " + sv.sub},
		{"activo hace", map[bool]string{true: durStr(sv.since), false: "—"}[sv.since > 0]},
		{"pid · tareas", fmt.Sprintf("%d · %d", sv.pid, sv.tasks)},
		{"memoria", map[bool]string{true: bytesStr(float64(sv.mem)), false: "—"}[sv.mem > 0]},
		{"reinicios", fmt.Sprint(sv.restarts)},
	}
	colW := iw / 2
	for i, p := range kv {
		cx, cy := ix+(i/3)*colW, iy+i%3
		if i%3 >= dh-2 {
			continue
		}
		sc.text(cx, cy, p[0], rDim, 14)
		st := rText
		if p[0] == "estado" && sv.active == "failed" || p[0] == "reinicios" && sv.restarts > 0 {
			st = rWarn
		}
		sc.text(cx+14, cy, p[1], st, colW-16)
	}
	if dh-2 >= 4 {
		sc.text(ix, iy+3, "r reiniciar · s iniciar/detener (usa sudo) · Enter ver logs del journal", rDim, iw)
	}
}
