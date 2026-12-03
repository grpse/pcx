package main

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Each enqueue starts a contender; only one scheduler runs per session.
func (s *Session) startScheduler() error {
	path, err := sessionPath(s.cfg.Name)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	log, err := os.OpenFile(path+".scheduler.log", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	c := exec.Command(exe, "__pcx_schedule", path)
	c.Stdout, c.Stderr = log, log
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}

func (s *Session) enqueueProcess(name string) string {
	record, err := s.record()
	if err != nil {
		return name + ": " + err.Error()
	}
	for _, n := range record.Queue {
		if n == name {
			return name + ": already queued"
		}
	}
	record.Queue = append(record.Queue, name)
	if err := saveSession(record); err != nil {
		return name + ": " + err.Error()
	}
	if err := s.startScheduler(); err != nil {
		record.Queue = record.Queue[:len(record.Queue)-1]
		_ = saveSession(record)
		return name + ": cannot start scheduler: " + err.Error()
	}
	return name + ": queued"
}

// cancelScheduled prevents both queued and future automatic restarts.
// The caller holds the manager lock, so it cannot race the scheduler.
func (s *Session) cancelScheduled(name string) (bool, error) {
	record, err := s.record()
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	queued := false
	for i, n := range record.Queue {
		if n == name {
			record.Queue = append(record.Queue[:i], record.Queue[i+1:]...)
			queued = true
			break
		}
	}
	_, monitored := record.Restarts[name]
	delete(record.Restarts, name)
	delete(record.RetryAfter, name)
	if queued || monitored {
		return queued, saveSession(record)
	}
	return false, nil
}

// collectRestarts appends completed runs after existing requests, in exit order.
func collectRestarts(record *processSession, cfg *Config) bool {
	type completion struct {
		name     string
		finished int64
		state    runState
	}
	var done []completion
	changed := false
	for name, path := range record.Restarts {
		p := cfg.Processes[name]
		if p == nil || record.Runs[name].StatePath != path {
			delete(record.Restarts, name)
			changed = true
			continue
		}
		var state runState
		if readJSON(path, &state) != nil || !state.Dead {
			continue
		}
		done = append(done, completion{name, state.FinishedAt, state})
	}
	sort.Slice(done, func(i, j int) bool {
		if done[i].finished == done[j].finished {
			return done[i].name < done[j].name
		}
		return done[i].finished < done[j].finished
	})
	for _, d := range done {
		delete(record.Restarts, d.name)
		changed = true
		policy := cfg.Processes[d.name].Availability.Restart
		if policy == "always" || ((policy == "on_failure" || policy == "on-failure") && d.state.ExitCode != 0) {
			queued := false
			for _, name := range record.Queue {
				if name == d.name {
					queued = true
					break
				}
			}
			if !queued {
				record.Queue = append(record.Queue, d.name)
				if record.RetryAfter == nil {
					record.RetryAfter = map[string]int64{}
				}
				record.RetryAfter[d.name] = d.finished + int64(time.Second)
			}
		}
	}
	return changed
}

func runScheduler(path string) int {
	lock, err := os.OpenFile(path+".scheduler.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if err == syscall.EWOULDBLOCK || err == syscall.EAGAIN {
			return 0
		}
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	for {
		manager, err := newHerdrBackend().lock()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		var record processSession
		err = readJSON(path, &record)
		if os.IsNotExist(err) {
			// Release the scheduler lock before the manager lock so a new
			// enqueue cannot lose its wakeup while this worker exits.
			_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
			unlockManager(manager)
			return 0
		}
		if err != nil {
			unlockManager(manager)
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		cfg, err := loadWithEnvironment(record.Config, record.WorkDir, record.Environment)
		if err != nil {
			unlockManager(manager)
			fmt.Fprintln(os.Stderr, err)
			time.Sleep(time.Second)
			continue
		}
		cfg.Name, cfg.Derived = record.Name, record.Derived
		if collectRestarts(&record, cfg) {
			if err := saveSession(record); err != nil {
				unlockManager(manager)
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
		}
		if len(record.Queue) == 0 {
			if len(record.Restarts) == 0 {
				_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
				unlockManager(manager)
				return 0
			}
			unlockManager(manager)
			time.Sleep(time.Second)
			continue
		}
		s := &Session{cfg: cfg, shell: record.Shell, backend: newHerdrBackend()}
		name := record.Queue[0]
		p := cfg.Processes[name]
		if wait := time.Until(time.Unix(0, record.RetryAfter[name])); wait > 0 {
			unlockManager(manager)
			if wait > time.Second {
				wait = time.Second
			}
			time.Sleep(wait)
			continue
		}
		if p == nil {
			record.Queue = record.Queue[1:]
			delete(record.RetryAfter, name)
			err = saveSession(record)
			unlockManager(manager)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
			continue
		}
		// Count existing managed and external processes, not queued entries.
		wins := map[string]Window{}
		for n, w := range record.Runs {
			wins[n] = windowState(w)
		}
		s.external(psTable(), wins)
		running := 0
		for _, w := range wins {
			if !w.Dead {
				running++
			}
		}
		w, already := wins[name]
		ready := already && !w.Dead
		if !ready && (cfg.Scheduling.MaxParallel == 0 || running < cfg.Scheduling.MaxParallel) {
			ready = memoryReady(cfg.Scheduling)
		}
		if !ready {
			unlockManager(manager)
			time.Sleep(time.Second)
			continue
		}
		launched := false
		if !already || w.Dead {
			w = record.Runs[name]
			w.Name = name
			// The scheduler, not the shell, owns restart decisions here.
			once := *p
			once.Availability.Restart = ""
			if err := s.launch(w, &once); err != nil {
				fmt.Fprintf(os.Stderr, "%s: launch: %v\n", name, err)
			} else {
				launched = true
			}
		}
		// launch updates the record; reload before removing the head.
		err = readJSON(path, &record)
		if err == nil && len(record.Queue) > 0 && record.Queue[0] == name {
			record.Queue = record.Queue[1:]
			delete(record.RetryAfter, name)
			if launched && (p.Availability.Restart == "always" || p.Availability.Restart == "on_failure" || p.Availability.Restart == "on-failure") {
				if record.Restarts == nil {
					record.Restarts = map[string]string{}
				}
				record.Restarts[name] = record.Runs[name].StatePath
			}
			err = saveSession(record)
		}
		unlockManager(manager)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if cfg.Scheduling.Memory.Enabled {
			time.Sleep(time.Second)
		}
	}
}

func memoryReady(s Scheduling) bool {
	if !s.Memory.Enabled {
		return true
	}
	available, total, err := availableMemory()
	if err != nil || total == 0 {
		return false
	}
	return available >= uint64(s.Memory.MinAvailableMB)*1024*1024 && float64(available)*100/float64(total) >= float64(s.Memory.MinAvailablePercent)
}

// availableMemory returns reclaimable host memory, in bytes. Fail closed when
// the platform cannot report it rather than launching under unknown pressure.
func availableMemory() (uint64, uint64, error) {
	switch runtime.GOOS {
	case "linux":
		data, err := os.ReadFile("/proc/meminfo")
		if err != nil {
			return 0, 0, err
		}
		var available, total uint64
		for _, line := range strings.Split(string(data), "\n") {
			f := strings.Fields(line)
			if len(f) < 2 {
				continue
			}
			n, e := strconv.ParseUint(f[1], 10, 64)
			if e != nil {
				continue
			}
			switch f[0] {
			case "MemAvailable:":
				available = n * 1024
			case "MemTotal:":
				total = n * 1024
			}
		}
		if total == 0 || available == 0 {
			return 0, 0, fmt.Errorf("memory information unavailable")
		}
		return available, total, nil
	case "darwin":
		totalText, err := exec.Command("sysctl", "-n", "hw.memsize").Output()
		if err != nil {
			return 0, 0, err
		}
		total, err := strconv.ParseUint(strings.TrimSpace(string(totalText)), 10, 64)
		if err != nil {
			return 0, 0, err
		}
		data, err := exec.Command("vm_stat").Output()
		if err != nil {
			return 0, 0, err
		}
		page := uint64(os.Getpagesize())
		var pages uint64
		for _, line := range strings.Split(string(data), "\n") {
			parts := strings.SplitN(line, ":", 2)
			if len(parts) != 2 {
				continue
			}
			switch strings.TrimSpace(parts[0]) {
			case "Pages free", "Pages inactive", "Pages speculative":
				n, e := strconv.ParseUint(strings.Trim(strings.TrimSpace(parts[1]), "."), 10, 64)
				if e == nil {
					pages += n
				}
			}
		}
		if pages == 0 || total == 0 {
			return 0, 0, fmt.Errorf("memory information unavailable")
		}
		return pages * page, total, nil
	default:
		return 0, 0, fmt.Errorf("memory scheduling unsupported on %s", runtime.GOOS)
	}
}
