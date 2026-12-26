package llamacpp

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// MaxLogBytes is the size above which a helper's log is emptied.
const MaxLogBytes = 10 << 20

// CapLog empties the log at path if it is over max bytes. The programs
// write in append mode, so they carry on at the new end.
func CapLog(path string, max int64) {
	if st, err := os.Stat(path); err == nil && st.Size() > max {
		_ = os.Truncate(path, 0)
	}
}

// MaxCacheBytes is the most the worker's cache of model parts may hold.
const MaxCacheBytes int64 = 100e9

// CacheCap is the cap for the worker's cache while it helps with a model
// of size bytes: twice the model, at most MaxCacheBytes.
func CacheCap(size int64) int64 {
	return min(2*size, MaxCacheBytes)
}

// TrimCache deletes the oldest files in the worker's cache (cacheDir, as
// given to WorkerEnv) until it holds at most max bytes.
func TrimCache(cacheDir string, max int64) {
	type file struct {
		path string
		size int64
		at   int64
	}
	var files []file
	var total int64
	_ = filepath.WalkDir(cacheDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		files = append(files, file{p, info.Size(), info.ModTime().UnixNano()})
		total += info.Size()
		return nil
	})
	if total <= max {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].at < files[j].at })
	for _, f := range files {
		if total <= max {
			return
		}
		if os.Remove(f.path) == nil {
			total -= f.size
		}
	}
}

// The process numbers of the helpers this gateway started, so a gateway
// that crashed does not leave them holding ports: the next start stops
// them (KillStale).
var pidMu sync.Mutex

func pidFile(stateDir string) string {
	return filepath.Join(stateDir, "llamacpp", "helpers.pid")
}

func readPIDs(stateDir string) []int {
	b, err := os.ReadFile(pidFile(stateDir))
	if err != nil {
		return nil
	}
	var out []int
	for _, f := range strings.Fields(string(b)) {
		if n, err := strconv.Atoi(f); err == nil && n > 0 {
			out = append(out, n)
		}
	}
	return out
}

func writePIDs(stateDir string, pids []int) error {
	if err := os.MkdirAll(filepath.Dir(pidFile(stateDir)), 0o700); err != nil {
		return err
	}
	var b strings.Builder
	for _, p := range pids {
		b.WriteString(strconv.Itoa(p) + "\n")
	}
	return os.WriteFile(pidFile(stateDir), []byte(b.String()), 0o600)
}

// RecordPID notes a helper this gateway started.
func RecordPID(stateDir string, pid int) error {
	pidMu.Lock()
	defer pidMu.Unlock()
	return writePIDs(stateDir, append(readPIDs(stateDir), pid))
}

// ForgetPID drops a helper that has stopped.
func ForgetPID(stateDir string, pid int) {
	pidMu.Lock()
	defer pidMu.Unlock()
	var keep []int
	for _, p := range readPIDs(stateDir) {
		if p != pid {
			keep = append(keep, p)
		}
	}
	_ = writePIDs(stateDir, keep)
}

// KillStale stops the helpers an earlier run started and did not stop
// (it crashed), checking each process still runs one of the helper programs
// at the places this app keeps them (its full path, not just its name)
// before stopping it. Call it once at start, before any helper runs.
func KillStale(stateDir string) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	paths := helperPaths(filepath.Dir(exe), stateDir, goos)
	killStale(stateDir, func(pid int) bool { return isHelper(pid, paths) })
}

// helperPaths are the full paths the helper programs can run from: the copy
// shipped beside the executable and, on Windows, the CUDA copy.
func helperPaths(exeDir, stateDir, system string) []string {
	ext := ""
	if system == "windows" {
		ext = ".exe"
	}
	bundled := filepath.Join(exeDir, "llama")
	if system == "darwin" {
		bundled = filepath.Join(exeDir, "..", "Helpers", "llama")
	}
	dirs := []string{filepath.Clean(bundled)}
	if system == "windows" && stateDir != "" {
		dirs = append(dirs, CUDADir(stateDir))
	}
	var out []string
	for _, d := range dirs {
		out = append(out, filepath.Join(d, workerName+ext), filepath.Join(d, serverName+ext))
	}
	return out
}

// samePath reports whether the program at got is one of want, comparing
// full paths with links resolved (and, on Windows, letter case).
func samePath(got string, want []string) bool {
	got = strings.Trim(strings.TrimSpace(got), `"`)
	if got == "" {
		return false
	}
	norm := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		p = filepath.Clean(p)
		if goos == "windows" {
			p = strings.ToLower(p)
		}
		return p
	}
	g := norm(got)
	for _, w := range want {
		if norm(w) == g {
			return true
		}
	}
	return false
}

func killStale(stateDir string, helper func(pid int) bool) {
	pidMu.Lock()
	defer pidMu.Unlock()
	for _, pid := range readPIDs(stateDir) {
		if pid == os.Getpid() || !helper(pid) {
			continue
		}
		if p, err := os.FindProcess(pid); err == nil {
			_ = p.Kill()
		}
	}
	_ = os.Remove(pidFile(stateDir))
}

// RunsAt reports whether process pid runs one of the programs at paths, by
// its full path. For other packages that stop what a crashed run left.
func RunsAt(pid int, paths []string) bool { return isHelper(pid, paths) }
