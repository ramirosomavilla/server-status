package main

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

type fileEnt struct {
	name      string
	dir, link bool
	size      int64
	mod       time.Time
	mode      fs.FileMode
}

type filesState struct {
	path     string
	all, vis []fileEnt
	sel, top int
	hidden   bool
	filter   string
	err      string
	remember map[string]string // dir → last selected name

	pvKey   string
	pvLines []string
	pvRoles []role
}

func (f *filesState) init() {
	f.remember = map[string]string{}
	f.path = "/"
	if h, err := os.UserHomeDir(); err == nil {
		f.path = h
	}
	f.reload()
}

func (f *filesState) cur() *fileEnt {
	if f.sel >= 0 && f.sel < len(f.vis) {
		return &f.vis[f.sel]
	}
	return nil
}

func (f *filesState) reload() {
	keep := ""
	if c := f.cur(); c != nil {
		keep = c.name
	}
	ents, err := os.ReadDir(f.path)
	f.err = ""
	if err != nil {
		f.err = err.Error()
	}
	f.all = f.all[:0]
	for _, e := range ents {
		info, err := e.Info()
		if err != nil {
			continue
		}
		fe := fileEnt{name: e.Name(), dir: info.IsDir(), size: info.Size(), mod: info.ModTime(), mode: info.Mode()}
		if info.Mode()&fs.ModeSymlink != 0 {
			fe.link = true
			if st, err := os.Stat(filepath.Join(f.path, e.Name())); err == nil {
				fe.dir, fe.size = st.IsDir(), st.Size()
			}
		}
		f.all = append(f.all, fe)
	}
	sort.Slice(f.all, func(i, j int) bool {
		if f.all[i].dir != f.all[j].dir {
			return f.all[i].dir
		}
		return strings.ToLower(f.all[i].name) < strings.ToLower(f.all[j].name)
	})
	f.apply(keep)
}

// apply recomputes the visible list and keeps the selection on the same name.
func (f *filesState) apply(keep string) {
	f.vis = f.vis[:0]
	q := strings.ToLower(f.filter)
	for _, e := range f.all {
		if (!f.hidden && strings.HasPrefix(e.name, ".")) || (q != "" && !strings.Contains(strings.ToLower(e.name), q)) {
			continue
		}
		f.vis = append(f.vis, e)
	}
	f.sel = min(f.sel, max(len(f.vis)-1, 0))
	for i, e := range f.vis {
		if e.name == keep {
			f.sel = i
		}
	}
}

func (f *filesState) cd(path, selectName string) {
	if c := f.cur(); c != nil {
		f.remember[f.path] = c.name
	}
	if _, err := os.ReadDir(path); err != nil {
		return
	}
	f.path, f.filter, f.sel, f.top = path, "", 0, 0
	if selectName == "" {
		selectName = f.remember[path]
	}
	f.all = nil
	f.vis = nil
	f.reload()
	for i, e := range f.vis {
		if e.name == selectName {
			f.sel = i
		}
	}
}

func (a *app) openEntry() {
	f := &a.fs
	e := f.cur()
	if e == nil {
		return
	}
	p := filepath.Join(f.path, e.name)
	if e.dir {
		if _, err := os.ReadDir(p); err != nil {
			a.flash("sin permiso para abrir "+e.name, true)
			return
		}
		f.cd(p, "")
		return
	}
	if e.size > 4<<20 {
		a.flash("archivo grande ("+bytesStr(float64(e.size))+"): usá e para editarlo", true)
		return
	}
	b, err := os.ReadFile(p)
	if err != nil {
		a.flash(err.Error(), true)
		return
	}
	if isBinary(b) {
		a.flash(e.name+" es un archivo binario", true)
		return
	}
	a.openPager(p, splitLines(b), nil)
}

func isBinary(b []byte) bool {
	if len(b) > 8192 {
		b = b[:8192]
	}
	return bytes.IndexByte(b, 0) >= 0 || !utf8.Valid(b) && !utf8.Valid(b[:max(0, len(b)-3)])
}

func (a *app) filesKey(ev event) {
	f := &a.fs
	page := max(a.list.h-1, 1)
	e := f.cur()
	switch {
	case ev.k == kUp || ev.k == kRune && ev.r == 'k':
		a.moveSel(-1)
	case ev.k == kDown || ev.k == kRune && ev.r == 'j':
		a.moveSel(1)
	case ev.k == kPgUp:
		a.moveSel(-page)
	case ev.k == kPgDn:
		a.moveSel(page)
	case ev.k == kHome || ev.k == kRune && ev.r == 'g':
		a.setSel(0)
	case ev.k == kEnd || ev.k == kRune && ev.r == 'G':
		a.setSel(1 << 30)
	case ev.k == kEnter || ev.k == kRight || ev.k == kRune && ev.r == 'l':
		a.openEntry()
	case ev.k == kLeft || ev.k == kBack || ev.k == kRune && ev.r == 'h':
		if f.path != "/" {
			f.cd(filepath.Dir(f.path), filepath.Base(f.path))
		}
	case ev.k == kEsc:
		if f.filter != "" {
			f.filter = ""
			f.apply("")
		}
	case ev.k == kRune && ev.r == '.':
		f.hidden = !f.hidden
		keep := ""
		if e != nil {
			keep = e.name
		}
		f.apply(keep)
	case ev.k == kRune && ev.r == '~':
		if h, err := os.UserHomeDir(); err == nil {
			f.cd(h, "")
		}
	case ev.k == kRune && ev.r == '/':
		a.prompt = &promptState{label: "Filtrar", value: f.filter, ok: func(v string) {
			f.filter = strings.TrimSpace(v)
			f.sel = 0
			f.apply("")
		}}
	case ev.k == kRune && ev.r == 'n':
		a.prompt = &promptState{label: "Nueva carpeta", ok: func(v string) {
			v = strings.TrimSpace(v)
			if v == "" {
				return
			}
			if strings.Contains(v, "/") {
				a.flash("el nombre no puede tener /", true)
				return
			}
			if err := os.Mkdir(filepath.Join(f.path, v), 0o755); err != nil {
				a.flash(err.Error(), true)
				return
			}
			f.reload()
			f.apply(v)
			a.flash("carpeta "+v+" creada", false)
		}}
	case e == nil:
	case ev.k == kRune && ev.r == 'e':
		if e.dir {
			a.flash("es una carpeta: Enter para abrirla", true)
			return
		}
		if err := a.runExternal(exec.Command(editor(), filepath.Join(f.path, e.name))); err != nil {
			a.flash("no se pudo abrir "+editor()+": "+err.Error(), true)
		}
		f.reload()
	case ev.k == kRune && ev.r == 'r':
		old := e.name
		a.prompt = &promptState{label: "Renombrar", value: old, ok: func(v string) {
			v = strings.TrimSpace(v)
			if v == "" || v == old {
				return
			}
			if strings.Contains(v, "/") {
				a.flash("el nombre no puede tener /", true)
				return
			}
			dst := filepath.Join(f.path, v)
			if _, err := os.Lstat(dst); err == nil {
				a.flash(v+" ya existe", true)
				return
			}
			if err := os.Rename(filepath.Join(f.path, old), dst); err != nil {
				a.flash(err.Error(), true)
				return
			}
			f.reload()
			f.apply(v)
		}}
	case ev.k == kRune && ev.r == 'd' || ev.k == kDel:
		name := e.name
		what := "el archivo"
		if e.dir {
			what = "la carpeta (y todo su contenido)"
		}
		a.confirm = &confirmState{fmt.Sprintf("¿Borrar %s %s? No se puede deshacer.", what, name), func() {
			if err := os.RemoveAll(filepath.Join(f.path, name)); err != nil {
				a.flash(err.Error(), true)
			} else {
				a.flash(name+" borrado", false)
			}
			f.reload()
		}}
	}
}

var months = []string{"ene", "feb", "mar", "abr", "may", "jun", "jul", "ago", "sep", "oct", "nov", "dic"}

func dateStr(t time.Time) string {
	m := months[t.Month()-1]
	if time.Since(t) > 180*24*time.Hour {
		return fmt.Sprintf("%02d %s  %d", t.Day(), m, t.Year())
	}
	return fmt.Sprintf("%02d %s %s", t.Day(), m, t.Format("15:04"))
}

func (a *app) drawFiles(x, y, w, h int) {
	f, sc := &a.fs, &a.scr
	listW := w
	if w >= 90 {
		listW = w * 60 / 100
	}
	info := fmt.Sprintf("%d elementos", len(f.vis))
	if f.filter != "" {
		info = "filtro \"" + f.filter + "\" · " + info
	} else if !f.hidden && len(f.all) > len(f.vis) {
		info += fmt.Sprintf(" · %d ocultos", len(f.all)-len(f.vis))
	}
	title := fitLeft(f.path, max(listW-utf8.RuneCountInString(info)-12, 10))
	sc.box(x, y, listW, h, title, info, true)
	ix, iy, iw, ih := x+2, y+1, listW-4, h-2
	if f.err != "" {
		sc.text(ix, iy, f.err, rCrit, iw)
		return
	}
	showMode := iw >= 70
	metaW := 10 + 1 + 13
	if showMode {
		metaW += 11
	}
	nameW := iw - metaW - 1
	f.top = scrollTop(f.sel, f.top, ih, len(f.vis))
	a.list = listArea{x: ix, y: iy, w: iw, h: ih, top: f.top, n: len(f.vis), kind: 3}
	if len(f.vis) == 0 {
		sc.text(ix, iy, "(vacía)", rDim, iw)
	}
	for r := 0; r < ih && f.top+r < len(f.vis); r++ {
		i := f.top + r
		e, ry := f.vis[i], iy+r
		sel := i == f.sel
		nameSt, metaSt := rText, rDim
		if e.dir {
			nameSt = rAccent
		}
		if sel {
			sc.fill(ix-1, ry, iw+2, 1, ' ', rKey)
			nameSt, metaSt = rKey, rKey
		}
		name := e.name
		if e.dir {
			name += "/"
		}
		if e.link {
			name += " @"
		}
		sc.text(ix, ry, fit(name, nameW), nameSt, nameW)
		size := ""
		if !e.dir {
			size = bytesStr(float64(e.size))
		}
		meta := fmt.Sprintf("%10s %13s", size, dateStr(e.mod))
		if showMode {
			meta += " " + e.mode.Perm().String()
		}
		sc.text(ix+iw-metaW, ry, meta, metaSt, metaW)
	}
	if listW < w {
		a.drawPreview(x+listW, y, w-listW, h)
	}
}

func (a *app) drawPreview(x, y, w, h int) {
	f, sc := &a.fs, &a.scr
	e := f.cur()
	if e == nil {
		sc.box(x, y, w, h, "vista previa", "", false)
		return
	}
	p := filepath.Join(f.path, e.name)
	key := fmt.Sprintf("%s|%d|%d", p, e.mod.UnixNano(), e.size)
	if key != f.pvKey {
		f.pvKey = key
		f.pvLines, f.pvRoles = previewLines(p, e)
	}
	right := ""
	if !e.dir {
		right = bytesStr(float64(e.size))
	}
	sc.box(x, y, w, h, trunc(e.name, w-16), right, false)
	for i, l := range f.pvLines {
		if i >= h-2 {
			break
		}
		sc.text(x+2, y+1+i, l, f.pvRoles[i], w-4)
	}
}

func previewLines(p string, e *fileEnt) ([]string, []role) {
	var lines []string
	var roles []role
	add := func(s string, r role) { lines = append(lines, s); roles = append(roles, r) }
	if e.dir {
		ents, err := os.ReadDir(p)
		if err != nil {
			add("sin permiso para leer", rCrit)
			return lines, roles
		}
		if len(ents) == 0 {
			add("(carpeta vacía)", rDim)
		}
		sort.Slice(ents, func(i, j int) bool {
			if ents[i].IsDir() != ents[j].IsDir() {
				return ents[i].IsDir()
			}
			return strings.ToLower(ents[i].Name()) < strings.ToLower(ents[j].Name())
		})
		for i, d := range ents {
			if i >= 200 {
				break
			}
			if d.IsDir() {
				add(d.Name()+"/", rAccent)
			} else {
				add(d.Name(), rText)
			}
		}
		return lines, roles
	}
	info := func() {
		add("", rText)
		add("modificado  "+e.mod.Format("2006-01-02 15:04"), rDim)
		add("permisos    "+e.mode.Perm().String(), rDim)
	}
	if e.size == 0 {
		add("(archivo vacío)", rDim)
		info()
		return lines, roles
	}
	fh, err := os.Open(p)
	if err != nil {
		add("sin permiso para leer", rCrit)
		info()
		return lines, roles
	}
	defer fh.Close()
	b, _ := io.ReadAll(io.LimitReader(fh, 16<<10))
	if isBinary(b) {
		add("archivo binario", rDim)
		info()
		return lines, roles
	}
	for _, l := range splitLines(b) {
		add(l, rText)
	}
	return lines, roles
}
