package main

import (
	"context"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

type service struct {
	name, desc     string
	active, sub    string
	pid, tasks     int
	restarts       int
	mem            uint64
	cpuNs          uint64
	cpu            float64 // % of one core since the previous sample
	since          float64 // seconds since it entered the active state
	cpuKnown, mem0 bool
}

type svcSample struct {
	ns uint64
	at time.Time
}

var svcProps = "Id,Description,ActiveState,SubState,MainPID,MemoryCurrent,CPUUsageNSec,ActiveEnterTimestampMonotonic,NRestarts,TasksCurrent"

// readServices lists loaded services (running, exited and failed) with their
// resource usage. Two execs: list-units for the names, show for the details.
func (c *collector) readServices(uptime float64) ([]service, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", "list-units", "--type=service", "--all",
		"--no-legend", "--plain", "--no-pager").Output()
	if err != nil {
		return nil, "systemctl no disponible"
	}
	var names []string
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) > 0 && f[0] == "●" {
			f = f[1:]
		}
		if len(f) < 4 || f[1] == "not-found" || (f[2] == "inactive" && f[3] == "dead") {
			continue
		}
		names = append(names, f[0])
	}
	if len(names) == 0 {
		return nil, ""
	}
	out, err = exec.CommandContext(ctx, "systemctl", append([]string{"show", "--no-pager", "-p", svcProps}, names...)...).Output()
	if err != nil {
		return nil, "systemctl show falló"
	}
	now := time.Now()
	if c.svcPrev == nil {
		c.svcPrev = map[string]svcSample{}
	}
	var list []service
	for _, block := range strings.Split(string(out), "\n\n") {
		kv := map[string]string{}
		for _, l := range strings.Split(block, "\n") {
			if k, v, ok := strings.Cut(l, "="); ok {
				kv[k] = v
			}
		}
		if kv["Id"] == "" {
			continue
		}
		num := func(k string) uint64 { n, _ := strconv.ParseUint(kv[k], 10, 64); return n }
		s := service{
			name:     strings.TrimSuffix(kv["Id"], ".service"),
			desc:     kv["Description"],
			active:   kv["ActiveState"],
			sub:      kv["SubState"],
			pid:      int(num("MainPID")),
			restarts: int(num("NRestarts")),
			tasks:    int(num("TasksCurrent")),
			mem:      num("MemoryCurrent"),
		}
		if s.mem == ^uint64(0) { // "[not set]"
			s.mem = 0
		}
		if mono := num("ActiveEnterTimestampMonotonic"); mono > 0 && s.active == "active" {
			s.since = uptime - float64(mono)/1e6
		}
		if v, err := strconv.ParseUint(kv["CPUUsageNSec"], 10, 64); err == nil && v != ^uint64(0) {
			s.cpuNs, s.cpuKnown = v, true
			if p, ok := c.svcPrev[s.name]; ok && v >= p.ns {
				if dt := now.Sub(p.at).Nanoseconds(); dt > 0 {
					s.cpu = float64(v-p.ns) / float64(dt) * 100
				}
			}
			c.svcPrev[s.name] = svcSample{v, now}
		}
		list = append(list, s)
	}
	rank := func(s service) int {
		switch {
		case s.active == "failed":
			return 0
		case s.sub == "running":
			return 1
		case s.active == "active":
			return 2
		}
		return 3
	}
	sort.Slice(list, func(i, j int) bool {
		if ri, rj := rank(list[i]), rank(list[j]); ri != rj {
			return ri < rj
		}
		return list[i].name < list[j].name
	})
	return list, ""
}

func (c *collector) serviceLogs(name string, n int) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "journalctl", "-u", name+".service", "-n", strconv.Itoa(n),
		"--no-pager", "-o", "short-iso", "--no-hostname").CombinedOutput()
	if err != nil && len(out) == 0 {
		return nil, err
	}
	return splitLines(out), nil
}

func serviceAction(name, action string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "sudo", "-n", "systemctl", action, name+".service").CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(msg, "password is required") {
			msg = "hace falta sudo sin contraseña"
		}
		if msg == "" {
			msg = err.Error()
		}
		return &actionErr{msg}
	}
	return nil
}

type actionErr struct{ s string }

func (e *actionErr) Error() string { return e.s }
