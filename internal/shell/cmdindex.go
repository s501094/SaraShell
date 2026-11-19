package shell

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// cmdIndex maps command names to their location on $PATH. It is built in a
// background goroutine because under WSL $PATH includes dozens of /mnt/c
// directories that take a long time to list; highlighting and completion
// then answer "does this command exist?" with a map lookup.
type cmdIndex struct {
	mu       sync.Mutex
	path     string            // $PATH the index was (or is being) built for
	built    time.Time         // when the current build started
	building bool              // a build is in progress
	done     chan struct{}     // closed when the in-progress build finishes
	names    map[string]string // name -> first full path; nil until first build
	exec     map[string]bool   // full path -> executable? (cached stats)
	fallback map[string]bool   // LookPath results used before the first build
}

// ensure starts a background rebuild if $PATH changed or the index is older
// than maxAge (0 = never stale).
func (ix *cmdIndex) ensure(path string, maxAge time.Duration) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if ix.done != nil && ix.path == path {
		if ix.building || maxAge == 0 || time.Since(ix.built) < maxAge {
			return
		}
	}
	done := make(chan struct{})
	ix.path, ix.built, ix.building, ix.done = path, time.Now(), true, done
	go func() {
		names := scanPath(path)
		ix.mu.Lock()
		if ix.done == done {
			ix.names, ix.building = names, false
			ix.exec = map[string]bool{}
			ix.fallback = nil
		}
		ix.mu.Unlock()
		close(done)
	}()
}

// wait blocks until the current build (if any) has finished.
func (ix *cmdIndex) wait() {
	ix.mu.Lock()
	done := ix.done
	ix.mu.Unlock()
	if done != nil {
		<-done
	}
}

// lookup returns the indexed path for name. known is false while the first
// build is still running.
func (ix *cmdIndex) lookup(name string) (path string, known bool) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if ix.names == nil {
		return "", false
	}
	return ix.names[name], true
}

// withPrefix returns name -> path for every indexed name starting with p.
func (ix *cmdIndex) withPrefix(p string) map[string]string {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	out := map[string]string{}
	for n, full := range ix.names {
		if strings.HasPrefix(n, p) {
			out[n] = full
		}
	}
	return out
}

func (ix *cmdIndex) isExec(full string) bool {
	ix.mu.Lock()
	ok, cached := ix.exec[full]
	ix.mu.Unlock()
	if cached {
		return ok
	}
	ok = isExecutable(full)
	ix.mu.Lock()
	if ix.exec != nil {
		ix.exec[full] = ok
	}
	ix.mu.Unlock()
	return ok
}

// fallbackLookup answers with exec.LookPath (cached) before the index exists.
func (ix *cmdIndex) fallbackLookup(name string) bool {
	ix.mu.Lock()
	ok, cached := ix.fallback[name]
	ix.mu.Unlock()
	if cached {
		return ok
	}
	_, err := exec.LookPath(name)
	ok = err == nil
	ix.mu.Lock()
	if ix.fallback == nil {
		ix.fallback = map[string]bool{}
	}
	ix.fallback[name] = ok
	ix.mu.Unlock()
	return ok
}

// scanPath lists every $PATH directory in parallel and keeps the first
// occurrence of each name, in $PATH order.
func scanPath(path string) map[string]string {
	dirs := filepath.SplitList(path)
	lists := make([][]string, len(dirs))
	var wg sync.WaitGroup
	for i, d := range dirs {
		if d == "" {
			continue
		}
		wg.Add(1)
		go func(i int, d string) {
			defer wg.Done()
			entries, _ := os.ReadDir(d)
			for _, e := range entries {
				if !e.IsDir() {
					lists[i] = append(lists[i], e.Name())
				}
			}
		}(i, d)
	}
	wg.Wait()
	names := map[string]string{}
	for i, list := range lists {
		for _, n := range list {
			if _, seen := names[n]; !seen {
				names[n] = filepath.Join(dirs[i], n)
			}
		}
	}
	return names
}

func isExecutable(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0
}

// RefreshCommands keeps the command index current; call it before each
// prompt. It rebuilds in the background when $PATH changes or every 30s, so
// newly installed programs are picked up.
func (s *Shell) RefreshCommands() {
	s.cmds.ensure(os.Getenv("PATH"), 30*time.Second)
}

// commandExists reports whether name would run as a command.
func (s *Shell) commandExists(name string) bool {
	if name == "" {
		return false
	}
	if builtins[name] != nil {
		return true
	}
	if _, ok := s.aliases[name]; ok {
		return true
	}
	if _, ok := s.funcs[name]; ok {
		return true
	}
	if strings.Contains(name, "/") {
		return isExecutable(name)
	}
	s.cmds.ensure(os.Getenv("PATH"), 0)
	if full, known := s.cmds.lookup(name); known {
		return full != "" && s.cmds.isExec(full)
	}
	return s.cmds.fallbackLookup(name)
}
