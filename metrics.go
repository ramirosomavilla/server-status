package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type cpuTimes struct{ total, idle uint64 }

type disk struct {
	mount       string
	used, avail uint64
}

type container struct {
	id, name, project, image, state, status string
	ports                                   []string
	hasStats                                bool
	cpu                                     float64
	mem                                     uint64
}

type snapshot struct {
	hostname, os, kernel string
	uptime               float64
	load                 [3]float64
	procs                int
	cpu                  float64
	cores                []float64
	memTotal, memUsed    uint64
	memCache             uint64
	swapTotal, swapUsed  uint64
	disks                []disk
	rx, tx               float64
	temp                 float64

	containers []container
	dockerErr  string

	services  []service
	svcActive int
	svcFailed []string
	svcErr    string
}

// collector keeps previous samples so rates are deltas between two refreshes.
type collector struct {
	prevCPU        []cpuTimes
	prevRx, prevTx uint64
	prevAt         time.Time
	cgPrev         map[string]cgSample
	cgPath         map[string]string
	docker         *http.Client
	dockerSlow     *http.Client // start/stop/restart can take ~10 s
	hostname, os   string
	kernel         string
	svcAt          time.Time
	svcEvery       time.Duration // 0 = every refresh (services tab open)
	svcPrev        map[string]svcSample
	services       []service
	svcErr         string
}

type cgSample struct {
	usage uint64
	at    time.Time
}

func newCollector() *collector {
	c := &collector{
		cgPrev:   map[string]cgSample{},
		cgPath:   map[string]string{},
		svcEvery: 10 * time.Second,
		docker: &http.Client{
			Timeout: 2 * time.Second,
			Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", "/var/run/docker.sock")
			}},
		},
	}
	c.dockerSlow = &http.Client{Timeout: 40 * time.Second, Transport: c.docker.Transport}
	c.hostname, _ = os.Hostname()
	c.kernel = readTrim("/proc/sys/kernel/osrelease")
	if b, err := os.ReadFile("/etc/os-release"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(l, "PRETTY_NAME="); ok {
				c.os = strings.Trim(v, `"`)
			}
		}
	}
	c.prevCPU = readCPU()
	c.prevRx, c.prevTx = readNet()
	c.prevAt = time.Now()
	return c
}

func (c *collector) collect() *snapshot {
	s := &snapshot{hostname: c.hostname, os: c.os, kernel: c.kernel}
	cpu := readCPU()
	rx, tx := readNet()
	now := time.Now()
	if len(cpu) > 0 && len(cpu) == len(c.prevCPU) {
		s.cpu = cpuPct(c.prevCPU[0], cpu[0])
		for i := 1; i < len(cpu); i++ {
			s.cores = append(s.cores, cpuPct(c.prevCPU[i], cpu[i]))
		}
	}
	if dt := now.Sub(c.prevAt).Seconds(); dt > 0 {
		if rx >= c.prevRx {
			s.rx = float64(rx-c.prevRx) / dt
		}
		if tx >= c.prevTx {
			s.tx = float64(tx-c.prevTx) / dt
		}
	}
	c.prevCPU, c.prevRx, c.prevTx, c.prevAt = cpu, rx, tx, now

	mem := readMeminfo()
	s.memTotal = mem["MemTotal"]
	if a := mem["MemAvailable"]; a <= s.memTotal {
		s.memUsed = s.memTotal - a
	}
	s.memCache = mem["Cached"] + mem["Buffers"] + mem["SReclaimable"]
	s.swapTotal = mem["SwapTotal"]
	if mem["SwapFree"] <= s.swapTotal {
		s.swapUsed = s.swapTotal - mem["SwapFree"]
	}
	if f := strings.Fields(readTrim("/proc/uptime")); len(f) > 0 {
		s.uptime, _ = strconv.ParseFloat(f[0], 64)
	}
	if f := strings.Fields(readTrim("/proc/loadavg")); len(f) >= 4 {
		for i := 0; i < 3; i++ {
			s.load[i], _ = strconv.ParseFloat(f[i], 64)
		}
		if _, total, ok := strings.Cut(f[3], "/"); ok {
			s.procs, _ = strconv.Atoi(total)
		}
	}
	s.disks = readDisks()
	s.temp = readTemp()
	s.containers, s.dockerErr = c.containers(now)

	// systemctl is an exec: refresh every 10 s unless the services tab is open
	if c.svcAt.IsZero() || now.Sub(c.svcAt) >= c.svcEvery {
		c.svcAt = now
		c.services, c.svcErr = c.readServices(s.uptime)
	}
	s.services, s.svcErr = c.services, c.svcErr
	for _, sv := range s.services {
		switch {
		case sv.active == "failed":
			s.svcFailed = append(s.svcFailed, sv.name)
		case sv.sub == "running":
			s.svcActive++
		}
	}
	return s
}

func cpuPct(a, b cpuTimes) float64 {
	if b.total <= a.total {
		return 0
	}
	return 100 * (1 - float64(b.idle-a.idle)/float64(b.total-a.total))
}

func readTrim(p string) string {
	b, _ := os.ReadFile(p)
	return strings.TrimSpace(string(b))
}

func readCPU() []cpuTimes {
	b, _ := os.ReadFile("/proc/stat")
	var out []cpuTimes
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(line, "cpu") {
			if len(out) > 0 {
				break
			}
			continue
		}
		f := strings.Fields(line)
		var t cpuTimes
		for i := 1; i < len(f) && i <= 8; i++ { // user nice system idle iowait irq softirq steal
			v, _ := strconv.ParseUint(f[i], 10, 64)
			t.total += v
			if i == 4 || i == 5 {
				t.idle += v
			}
		}
		out = append(out, t)
	}
	return out
}

func readMeminfo() map[string]uint64 {
	m := map[string]uint64{}
	b, _ := os.ReadFile("/proc/meminfo")
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(line, ":")
		if f := strings.Fields(v); ok && len(f) > 0 {
			n, _ := strconv.ParseUint(f[0], 10, 64)
			m[k] = n * 1024
		}
	}
	return m
}

var virtualIf = []string{"lo", "veth", "docker", "br-", "virbr", "cni", "flannel", "tailscale", "wg"}

func readNet() (rx, tx uint64) {
	b, _ := os.ReadFile("/proc/net/dev")
	for _, line := range strings.Split(string(b), "\n") {
		name, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		skip := false
		for _, p := range virtualIf {
			skip = skip || strings.HasPrefix(name, p)
		}
		f := strings.Fields(rest)
		if skip || len(f) < 9 {
			continue
		}
		r, _ := strconv.ParseUint(f[0], 10, 64)
		t, _ := strconv.ParseUint(f[8], 10, 64)
		rx += r
		tx += t
	}
	return
}

var diskFS = map[string]bool{"ext4": true, "ext3": true, "xfs": true, "btrfs": true, "zfs": true,
	"vfat": true, "exfat": true, "ntfs": true, "ntfs3": true, "fuseblk": true, "f2fs": true}

func readDisks() []disk {
	b, _ := os.ReadFile("/proc/mounts")
	seen := map[string]bool{}
	var out []disk
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		dev, mnt := f[0], strings.ReplaceAll(f[1], `\040`, " ")
		if !diskFS[f[2]] || seen[dev] || strings.HasPrefix(mnt, "/snap/") ||
			strings.HasPrefix(mnt, "/var/lib/docker") || strings.HasPrefix(mnt, "/boot") {
			continue
		}
		var st syscall.Statfs_t
		if syscall.Statfs(mnt, &st) != nil || st.Blocks == 0 {
			continue
		}
		seen[dev] = true
		bs := uint64(st.Bsize)
		out = append(out, disk{mount: mnt, used: (st.Blocks - st.Bfree) * bs, avail: st.Bavail * bs})
	}
	return out
}

func readTemp() float64 {
	var paths []string
	hw, _ := filepath.Glob("/sys/class/hwmon/hwmon*")
	for _, d := range hw {
		switch readTrim(d + "/name") {
		case "coretemp", "k10temp", "zenpower", "cpu_thermal", "soc_thermal":
			p, _ := filepath.Glob(d + "/temp*_input")
			paths = append(paths, p...)
		}
	}
	if len(paths) == 0 {
		paths, _ = filepath.Glob("/sys/class/thermal/thermal_zone*/temp")
	}
	max := 0.0
	for _, p := range paths {
		if v, err := strconv.ParseFloat(readTrim(p), 64); err == nil && v/1000 > max && v/1000 < 150 {
			max = v / 1000
		}
	}
	return max
}

func (c *collector) containers(now time.Time) ([]container, string) {
	resp, err := c.docker.Get("http://docker/containers/json?all=1")
	if err != nil {
		return nil, "Docker no responde"
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "Docker: " + resp.Status
	}
	var raw []struct {
		ID     string            `json:"Id"`
		Names  []string          `json:"Names"`
		Image  string            `json:"Image"`
		State  string            `json:"State"`
		Status string            `json:"Status"`
		Labels map[string]string `json:"Labels"`
		Ports  []struct {
			PrivatePort int    `json:"PrivatePort"`
			PublicPort  int    `json:"PublicPort"`
			Type        string `json:"Type"`
		} `json:"Ports"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, "Docker: respuesta inválida"
	}
	running := map[string]bool{}
	out := make([]container, 0, len(raw))
	for _, r := range raw {
		ct := container{id: r.ID, image: r.Image, state: r.State, status: r.Status, project: r.Labels["com.docker.compose.project"]}
		seen := map[int]bool{}
		for _, p := range r.Ports {
			if p.PublicPort > 0 && !seen[p.PublicPort] {
				seen[p.PublicPort] = true
				ct.ports = append(ct.ports, strconv.Itoa(p.PublicPort))
			}
		}
		if len(r.Names) > 0 {
			ct.name = strings.TrimPrefix(r.Names[0], "/")
		}
		if r.State == "running" {
			running[r.ID] = true
			if dir := c.cgroupDir(r.ID); dir != "" {
				ct.hasStats = true
				usage := cgCPU(dir)
				if p, ok := c.cgPrev[r.ID]; ok && usage >= p.usage {
					if dt := now.Sub(p.at).Microseconds(); dt > 0 {
						ct.cpu = float64(usage-p.usage) / float64(dt) * 100
					}
				}
				c.cgPrev[r.ID] = cgSample{usage, now}
				ct.mem = cgMem(dir)
			}
		}
		out = append(out, ct)
	}
	for id := range c.cgPrev {
		if !running[id] {
			delete(c.cgPrev, id)
			delete(c.cgPath, id)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].state == "running") != (out[j].state == "running") {
			return out[i].state == "running"
		}
		if out[i].project != out[j].project {
			return out[i].project < out[j].project
		}
		return out[i].name < out[j].name
	})
	return out, ""
}

func (c *collector) cgroupDir(id string) string {
	if p, ok := c.cgPath[id]; ok {
		return p
	}
	cands := []string{"/sys/fs/cgroup/system.slice/docker-" + id + ".scope", "/sys/fs/cgroup/docker/" + id}
	for _, pat := range []string{"/sys/fs/cgroup/*/docker-" + id + ".scope", "/sys/fs/cgroup/*/*/docker-" + id + ".scope"} {
		m, _ := filepath.Glob(pat)
		cands = append(cands, m...)
	}
	for _, d := range cands {
		if _, err := os.Stat(d + "/cpu.stat"); err == nil {
			c.cgPath[id] = d
			return d
		}
	}
	return ""
}

func cgCPU(dir string) uint64 {
	b, _ := os.ReadFile(dir + "/cpu.stat")
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "usage_usec "); ok {
			n, _ := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
			return n
		}
	}
	return 0
}

// cgMem: memory.current minus inactive file cache, like `docker stats`.
func cgMem(dir string) uint64 {
	used, _ := strconv.ParseUint(readTrim(dir+"/memory.current"), 10, 64)
	b, _ := os.ReadFile(dir + "/memory.stat")
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "inactive_file "); ok {
			if n, _ := strconv.ParseUint(strings.TrimSpace(v), 10, 64); n < used {
				used -= n
			}
			break
		}
	}
	return used
}

func (c *collector) dockerAction(id, action string) error {
	u := "http://docker/containers/" + id + "/" + action
	if action != "start" {
		u += "?t=10"
	}
	resp, err := c.dockerSlow.Post(u, "", nil)
	if err != nil {
		return errors.New("Docker no responde")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotModified {
		return nil
	}
	return dockerErr(resp)
}

func (c *collector) dockerLogs(id string, tail int) ([]string, error) {
	resp, err := c.docker.Get(fmt.Sprintf("http://docker/containers/%s/logs?stdout=1&stderr=1&tail=%d", id, tail))
	if err != nil {
		return nil, errors.New("Docker no responde")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, dockerErr(resp)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	return splitLines(demux(b)), nil
}

func dockerErr(resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var m struct{ Message string }
	if json.Unmarshal(b, &m) == nil && m.Message != "" {
		return errors.New(m.Message)
	}
	return errors.New("Docker: " + resp.Status)
}

// demux strips Docker's 8-byte stream frame headers (absent when the container has a TTY).
func demux(b []byte) []byte {
	if len(b) < 8 || b[0] > 2 || b[1] != 0 || b[2] != 0 || b[3] != 0 {
		return b
	}
	var out bytes.Buffer
	for len(b) >= 8 {
		n := min(int(binary.BigEndian.Uint32(b[4:8])), len(b)-8)
		out.Write(b[8 : 8+n])
		b = b[8+n:]
	}
	return out.Bytes()
}

// splitLines turns text into display lines: tabs expanded, CR and ANSI escapes removed.
func splitLines(b []byte) []string {
	s := strings.TrimRight(string(b), "\n")
	if s == "" {
		return nil
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = cleanLine(l)
	}
	return lines
}

func cleanLine(l string) string {
	var sb strings.Builder
	for i := 0; i < len(l); i++ {
		switch ch := l[i]; {
		case ch == 0x1b: // skip CSI sequence
			j := i + 1
			if j < len(l) && l[j] == '[' {
				j++
				for j < len(l) && (l[j] < 0x40 || l[j] > 0x7e) {
					j++
				}
			}
			i = j
		case ch == '\t':
			sb.WriteString("    ")
		case ch == '\r':
		default:
			sb.WriteByte(ch)
		}
	}
	return sb.String()
}
