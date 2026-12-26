package jobs

import (
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	expsys "github.com/tetratelabs/wazero/experimental/sys"
	"github.com/tetratelabs/wazero/sys"
)

// memFS is the only file system a boxed program sees. It lives in memory
// and has no link to this computer's disk: there is no host path behind any
// name, so "../..", an absolute path or a link has nowhere to lead. (The
// runtime's own folder mounts let a program walk out with "../", so they
// are not used.)
//
// Links, changes of mode and device files are not supported: those calls
// answer ENOSYS from the embedded type.
type memFS struct {
	expsys.UnimplementedFS

	mu       sync.Mutex
	root     *memNode
	readOnly bool
	used     int64 // bytes in all files
	max      int64 // cap on used
	files    int   // files and folders
	maxFiles int
	over     bool // a write was refused for the cap
	nextIno  uint64
}

// offset is int64 by another name. The runtime's Seek answers its own error
// type, and go vet takes a method Seek(int64, int) for a wrong io.Seeker.
type offset = int64

type memNode struct {
	ino  uint64
	dir  bool
	data []byte
	kids map[string]*memNode
	mod  time.Time
}

func newMemFS(maxBytes int64, maxFiles int) *memFS {
	f := &memFS{max: maxBytes, maxFiles: maxFiles}
	f.root = f.node(true)
	return f
}

func (f *memFS) node(dir bool) *memNode {
	f.nextIno++
	n := &memNode{ino: f.nextIno, dir: dir, mod: time.Now()}
	if dir {
		n.kids = map[string]*memNode{}
	}
	return n
}

// split cleans name against the root: whatever dots it holds, the result is
// inside.
func split(name string) []string {
	c := path.Clean("/" + strings.ReplaceAll(name, "\\", "/"))
	if c == "/" {
		return nil
	}
	return strings.Split(c[1:], "/")
}

// find returns the node at name, its parent and its last name. The node is
// nil when only the parent exists.
func (f *memFS) find(name string) (n, parent *memNode, last string, errno expsys.Errno) {
	n = f.root
	parts := split(name)
	for i, p := range parts {
		if !n.dir {
			return nil, nil, "", expsys.ENOTDIR
		}
		next := n.kids[p]
		if next == nil {
			if i == len(parts)-1 {
				return nil, n, p, 0
			}
			return nil, nil, "", expsys.ENOENT
		}
		parent, last, n = n, p, next
	}
	return n, parent, last, 0
}

func (n *memNode) stat() sys.Stat_t {
	t := n.mod.UnixNano()
	st := sys.Stat_t{Ino: n.ino, Nlink: 1, Size: int64(len(n.data)), Mode: 0o600, Atim: t, Mtim: t, Ctim: t}
	if n.dir {
		st.Mode = fs.ModeDir | 0o700
	}
	return st
}

func (f *memFS) OpenFile(name string, flag expsys.Oflag, _ fs.FileMode) (expsys.File, expsys.Errno) {
	f.mu.Lock()
	defer f.mu.Unlock()
	write := flag&(expsys.O_RDWR|expsys.O_WRONLY) != 0
	if f.readOnly && (write || flag&(expsys.O_CREAT|expsys.O_TRUNC) != 0) {
		return nil, expsys.EROFS
	}
	n, parent, last, errno := f.find(name)
	if errno != 0 {
		return nil, errno
	}
	if n == nil {
		if flag&expsys.O_CREAT == 0 {
			return nil, expsys.ENOENT
		}
		if f.files >= f.maxFiles {
			f.over = true
			return nil, expsys.EIO
		}
		n = f.node(false)
		parent.kids[last] = n
		f.files++
	} else if flag&expsys.O_CREAT != 0 && flag&expsys.O_EXCL != 0 {
		return nil, expsys.EEXIST
	}
	if n.dir {
		if write {
			return nil, expsys.EISDIR
		}
		return &memDir{f: f, n: n}, 0
	}
	if flag&expsys.O_DIRECTORY != 0 {
		return nil, expsys.ENOTDIR
	}
	if flag&expsys.O_TRUNC != 0 {
		f.used -= int64(len(n.data))
		n.data, n.mod = nil, time.Now()
	}
	return &memFile{f: f, n: n, write: write, read: flag&expsys.O_WRONLY == 0, app: flag&expsys.O_APPEND != 0}, 0
}

func (f *memFS) Stat(name string) (sys.Stat_t, expsys.Errno) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, _, _, errno := f.find(name)
	if errno != 0 {
		return sys.Stat_t{}, errno
	}
	if n == nil {
		return sys.Stat_t{}, expsys.ENOENT
	}
	return n.stat(), 0
}

func (f *memFS) Lstat(name string) (sys.Stat_t, expsys.Errno) { return f.Stat(name) }

func (f *memFS) Mkdir(name string, _ fs.FileMode) expsys.Errno {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readOnly {
		return expsys.EROFS
	}
	n, parent, last, errno := f.find(name)
	switch {
	case errno != 0:
		return errno
	case n != nil:
		return expsys.EEXIST
	case f.files >= f.maxFiles:
		f.over = true
		return expsys.EIO
	}
	parent.kids[last] = f.node(true)
	f.files++
	return 0
}

func (f *memFS) remove(name string, dir bool) expsys.Errno {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readOnly {
		return expsys.EROFS
	}
	n, parent, last, errno := f.find(name)
	switch {
	case errno != 0:
		return errno
	case n == nil:
		return expsys.ENOENT
	case parent == nil:
		return expsys.EPERM
	case dir && !n.dir:
		return expsys.ENOTDIR
	case !dir && n.dir:
		return expsys.EISDIR
	case len(n.kids) > 0:
		return expsys.ENOTEMPTY
	}
	f.drop(n)
	delete(parent.kids, last)
	return 0
}

// drop takes n off the counts. Its bytes are given back even if the
// program still has it open: writes through that handle then count again
// from nothing, so the handle is emptied too.
func (f *memFS) drop(n *memNode) {
	f.used -= int64(len(n.data))
	n.data = nil
	f.files--
}

func (f *memFS) Rmdir(name string) expsys.Errno  { return f.remove(name, true) }
func (f *memFS) Unlink(name string) expsys.Errno { return f.remove(name, false) }

func (f *memFS) Rename(from, to string) expsys.Errno {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readOnly {
		return expsys.EROFS
	}
	src, sp, sl, errno := f.find(from)
	if errno != 0 {
		return errno
	}
	if src == nil {
		return expsys.ENOENT
	}
	dst, dp, dl, errno := f.find(to)
	if errno != 0 {
		return errno
	}
	if sp == nil || dp == nil {
		return expsys.EPERM
	}
	if src == dst {
		return 0
	}
	// A folder cannot be moved into itself: it would leave the tree.
	if src.dir {
		a, b := split(from), split(to)
		if len(b) > len(a) && strings.Join(b[:len(a)], "/") == strings.Join(a, "/") {
			return expsys.EINVAL
		}
	}
	if dst != nil {
		switch {
		case dst.dir && !src.dir:
			return expsys.EISDIR
		case !dst.dir && src.dir:
			return expsys.ENOTDIR
		case len(dst.kids) > 0:
			return expsys.ENOTEMPTY
		}
		f.drop(dst)
	}
	delete(sp.kids, sl)
	dp.kids[dl] = src
	return 0
}

func (f *memFS) Utimens(name string, _, _ int64) expsys.Errno {
	if f.readOnly {
		return expsys.EROFS
	}
	_, errno := f.Stat(name)
	return errno
}

// put adds a file, making its folders. It is for this package, not the
// program, so the read-only mark does not stop it.
func (f *memFS) put(name string, data []byte) {
	parts := split(name)
	if len(parts) == 0 {
		return
	}
	n := f.root
	for _, p := range parts[:len(parts)-1] {
		if n.kids[p] == nil {
			n.kids[p] = f.node(true)
		}
		n = n.kids[p]
	}
	file := f.node(false)
	file.data = data
	n.kids[parts[len(parts)-1]] = file
}

// all lists every file, sorted by name.
func (f *memFS) all() []File {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []File
	var walk func(prefix string, n *memNode)
	walk = func(prefix string, n *memNode) {
		for name, k := range n.kids {
			if k.dir {
				walk(prefix+name+"/", k)
			} else {
				out = append(out, File{Name: prefix + name, Data: k.data})
			}
		}
	}
	walk("", f.root)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

type memDir struct {
	expsys.UnimplementedFile
	expsys.DirFile
	f    *memFS
	n    *memNode
	list []expsys.Dirent
	read bool
}

func (d *memDir) IsAppend() bool                           { return false }
func (d *memDir) SetAppend(b bool) expsys.Errno            { return d.DirFile.SetAppend(b) }
func (d *memDir) IsDir() (bool, expsys.Errno)              { return true, 0 }
func (d *memDir) Read(b []byte) (int, expsys.Errno)        { return d.DirFile.Read(b) }
func (d *memDir) Write(b []byte) (int, expsys.Errno)       { return d.DirFile.Write(b) }
func (d *memDir) Truncate(n int64) expsys.Errno            { return d.DirFile.Truncate(n) }
func (d *memDir) Dev() (uint64, expsys.Errno)              { return 0, 0 }
func (d *memDir) Ino() (sys.Inode, expsys.Errno)           { return d.n.ino, 0 }
func (d *memDir) Close() expsys.Errno                      { return 0 }
func (d *memDir) Sync() expsys.Errno                       { return 0 }
func (d *memDir) Datasync() expsys.Errno                   { return 0 }
func (d *memDir) Pread([]byte, int64) (int, expsys.Errno)  { return 0, expsys.EISDIR }
func (d *memDir) Pwrite([]byte, int64) (int, expsys.Errno) { return 0, expsys.EISDIR }

func (d *memDir) Stat() (sys.Stat_t, expsys.Errno) {
	d.f.mu.Lock()
	defer d.f.mu.Unlock()
	return d.n.stat(), 0
}

// Seek only rewinds, which is all a folder listing needs.
func (d *memDir) Seek(off offset, whence int) (int64, expsys.Errno) {
	if off != 0 || whence != io.SeekStart {
		return 0, expsys.EINVAL
	}
	d.read, d.list = false, nil
	return 0, 0
}

func (d *memDir) Readdir(n int) ([]expsys.Dirent, expsys.Errno) {
	d.f.mu.Lock()
	defer d.f.mu.Unlock()
	if !d.read {
		d.read = true
		for name, k := range d.n.kids {
			e := expsys.Dirent{Ino: k.ino, Name: name}
			if k.dir {
				e.Type = fs.ModeDir
			}
			d.list = append(d.list, e)
		}
		sort.Slice(d.list, func(i, j int) bool { return d.list[i].Name < d.list[j].Name })
	}
	if n <= 0 || n > len(d.list) {
		n = len(d.list)
	}
	out := d.list[:n]
	d.list = d.list[n:]
	return out, 0
}

type memFile struct {
	expsys.UnimplementedFile
	f                *memFS
	n                *memNode
	off              int64
	read, write, app bool
}

func (m *memFile) Dev() (uint64, expsys.Errno)                 { return 0, 0 }
func (m *memFile) Ino() (sys.Inode, expsys.Errno)              { return m.n.ino, 0 }
func (m *memFile) IsDir() (bool, expsys.Errno)                 { return false, 0 }
func (m *memFile) IsAppend() bool                              { return m.app }
func (m *memFile) SetAppend(b bool) expsys.Errno               { m.app = b; return 0 }
func (m *memFile) Sync() expsys.Errno                          { return 0 }
func (m *memFile) Datasync() expsys.Errno                      { return 0 }
func (m *memFile) Close() expsys.Errno                         { return 0 }
func (m *memFile) Utimens(int64, int64) expsys.Errno           { return 0 }
func (m *memFile) Readdir(int) ([]expsys.Dirent, expsys.Errno) { return nil, expsys.ENOTDIR }

func (m *memFile) Stat() (sys.Stat_t, expsys.Errno) {
	m.f.mu.Lock()
	defer m.f.mu.Unlock()
	return m.n.stat(), 0
}

func (m *memFile) Pread(b []byte, off int64) (int, expsys.Errno) {
	m.f.mu.Lock()
	defer m.f.mu.Unlock()
	if !m.read {
		return 0, expsys.EBADF
	}
	if off < 0 {
		return 0, expsys.EINVAL
	}
	if off >= int64(len(m.n.data)) {
		return 0, 0
	}
	return copy(b, m.n.data[off:]), 0
}

func (m *memFile) Read(b []byte) (int, expsys.Errno) {
	n, errno := m.Pread(b, m.off)
	m.off += int64(n)
	return n, errno
}

// resize sets the file's length, checked against the cap before anything is
// allocated. The caller holds the lock.
func (m *memFile) resize(size int64) expsys.Errno {
	old := int64(len(m.n.data))
	if size < 0 {
		return expsys.EINVAL
	}
	if size > old && (size > m.f.max || m.f.used-old > m.f.max-size) {
		m.f.over = true
		return expsys.EIO
	}
	switch {
	case size <= old:
		m.n.data = m.n.data[:size]
	case size <= int64(cap(m.n.data)):
		m.n.data = m.n.data[:size]
		clear(m.n.data[old:])
	default:
		c := min(max(size, 2*old), m.f.max)
		d := make([]byte, size, c)
		copy(d, m.n.data)
		m.n.data = d
	}
	m.f.used += size - old
	return 0
}

func (m *memFile) Pwrite(b []byte, off int64) (int, expsys.Errno) {
	m.f.mu.Lock()
	defer m.f.mu.Unlock()
	if !m.write || m.f.readOnly {
		return 0, expsys.EBADF
	}
	if off < 0 || off > m.f.max {
		m.f.over = m.f.over || off > 0
		return 0, expsys.EINVAL
	}
	if end := off + int64(len(b)); end > int64(len(m.n.data)) {
		if errno := m.resize(end); errno != 0 {
			return 0, errno
		}
	}
	m.n.mod = time.Now()
	return copy(m.n.data[off:], b), 0
}

func (m *memFile) Write(b []byte) (int, expsys.Errno) {
	if m.app {
		m.f.mu.Lock()
		m.off = int64(len(m.n.data))
		m.f.mu.Unlock()
	}
	n, errno := m.Pwrite(b, m.off)
	m.off += int64(n)
	return n, errno
}

func (m *memFile) Truncate(size int64) expsys.Errno {
	m.f.mu.Lock()
	defer m.f.mu.Unlock()
	if !m.write || m.f.readOnly {
		return expsys.EBADF
	}
	return m.resize(size)
}

func (m *memFile) Seek(off offset, whence int) (int64, expsys.Errno) {
	m.f.mu.Lock()
	defer m.f.mu.Unlock()
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		off += m.off
	case io.SeekEnd:
		off += int64(len(m.n.data))
	default:
		return 0, expsys.EINVAL
	}
	if off < 0 {
		return 0, expsys.EINVAL
	}
	m.off = off
	return off, 0
}
