// Package files shares one folder with the person's other computers, over
// WebDAV, which Macs, Windows and Linux can all open as a drive.
//
// Two things are never allowed to happen to someone's file: a save that
// breaks off must not harm the copy already there, and a deleted file must
// not be gone at once. So a save is written beside the folder's files and
// put in place only when all of it has arrived, and a deleted or replaced
// file is kept for KeepDeleted.
package files

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/net/webdav"
)

const (
	// KeepDeleted is how long a deleted file can still be found, in
	// DeletedDir inside the folder.
	KeepDeleted = 30 * 24 * time.Hour
	DeletedDir  = ".trace-deleted"
	// settled is how long a file has been as it is before a save over it
	// keeps the old one: an app that saves every few seconds would fill the
	// disk.
	settled     = 10 * time.Minute
	incomingDir = ".trace-incoming"
)

// folder is a webdav.FileSystem that cannot reach outside its root, whatever
// a path or a link in it says.
type folder struct {
	root *os.Root
	n    atomic.Int64
}

func openFolder(dir string) (*folder, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	f := &folder{root: root}
	for _, d := range []string{DeletedDir, incomingDir} {
		if err := root.Mkdir(d, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			root.Close()
			return nil, err
		}
	}
	// Saves that were under way when this computer went off.
	for _, e := range f.list(incomingDir) {
		_ = root.Remove(incomingDir + "/" + e.Name())
	}
	return f, nil
}

func (f *folder) list(dir string) []fs.FileInfo {
	d, err := f.root.Open(dir)
	if err != nil {
		return nil
	}
	defer d.Close()
	es, _ := d.Readdir(-1)
	return es
}

// clear removes what was deleted longer ago than KeepDeleted.
func (f *folder) clear(now time.Time) {
	for _, e := range f.list(DeletedDir) {
		at, _, _ := strings.Cut(e.Name(), "-")
		if ns, err := strconv.ParseInt(at, 10, 64); err == nil && now.Sub(time.Unix(0, ns)) > KeepDeleted {
			_ = f.root.RemoveAll(DeletedDir + "/" + e.Name())
		}
	}
}

// local turns a WebDAV path into one under the root. The folder's own two
// directories don't exist as far as the others can tell.
func local(name string) (string, error) {
	p := strings.TrimPrefix(path.Clean("/"+name), "/")
	if p == "" {
		return ".", nil
	}
	first, _, _ := strings.Cut(p, "/")
	if own(first) {
		return "", fs.ErrNotExist
	}
	return p, nil
}

// own ignores case, as most Mac and Windows disks do.
func own(name string) bool {
	return strings.EqualFold(name, DeletedDir) || strings.EqualFold(name, incomingDir)
}

func (f *folder) Mkdir(_ context.Context, name string, _ os.FileMode) error {
	p, err := local(name)
	if err != nil {
		return fs.ErrPermission
	}
	return f.root.Mkdir(p, 0o755)
}

func (f *folder) Stat(_ context.Context, name string) (os.FileInfo, error) {
	p, err := local(name)
	if err != nil {
		return nil, err
	}
	return f.root.Stat(p)
}

func (f *folder) Rename(_ context.Context, from, to string) error {
	a, err := local(from)
	if err != nil {
		return err
	}
	b, err := local(to)
	if err != nil || a == "." || b == "." {
		return fs.ErrPermission
	}
	return f.root.Rename(a, b)
}

// RemoveAll keeps what it removes for a while, but for the small files a Mac
// leaves everywhere.
func (f *folder) RemoveAll(ctx context.Context, name string) error {
	p, err := local(name)
	if err != nil {
		return err
	}
	if p == "." {
		return fs.ErrPermission
	}
	// A move first removes what is where it is going. Where capitals make no
	// difference, "Report" going to "report" is the file itself.
	if m, _ := ctx.Value(moveKey{}).(*move); m != nil && f.same(m.from, p) {
		if m.copy {
			return fs.ErrPermission
		}
		return nil
	}
	if litter(p) {
		return f.root.RemoveAll(p)
	}
	keep, err := f.keep()
	if err != nil {
		return err
	}
	return f.root.Rename(p, keep+"/"+path.Base(p))
}

// litter is the small files a Mac leaves everywhere.
func litter(p string) bool {
	base := path.Base(p)
	return base == ".DS_Store" || strings.HasPrefix(base, "._")
}

// keep makes a new place in DeletedDir.
func (f *folder) keep() (string, error) {
	keep := DeletedDir + "/" + strconv.FormatInt(time.Now().UnixNano(), 10) + "-" + strconv.FormatInt(f.n.Add(1), 10)
	return keep, f.root.Mkdir(keep, 0o700)
}

// same reports whether two names are one file.
func (f *folder) same(a, b string) bool {
	x, err := f.root.Lstat(a)
	if err != nil {
		return false
	}
	y, err := f.root.Lstat(b)
	return err == nil && os.SameFile(x, y)
}

// keepOld keeps the file at p, which a save is about to replace. It stays in
// place too, so there is no moment without one.
func (f *folder) keepOld(p string) error {
	old, err := f.root.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if old.Size() == 0 || litter(p) || time.Since(old.ModTime()) < settled {
		return nil
	}
	keep, err := f.keep()
	if err != nil {
		return err
	}
	if to := keep + "/" + path.Base(p); f.root.Link(p, to) != nil { // not every disk has links
		return f.root.Rename(p, to)
	}
	return nil
}

// move is a move or copy under way, and what it is of.
type move struct {
	from string
	copy bool
}

type moveKey struct{}

func (f *folder) OpenFile(ctx context.Context, name string, flag int, perm os.FileMode) (webdav.File, error) {
	p, err := local(name)
	if err != nil {
		if flag&os.O_CREATE != 0 {
			return nil, fs.ErrPermission
		}
		return nil, err
	}
	if flag&os.O_TRUNC == 0 {
		file, err := f.root.OpenFile(p, flag, 0o644)
		if err != nil {
			return nil, err
		}
		return &plain{File: file, in: f, path: p}, nil
	}
	mode := fs.FileMode(0o644)
	switch old, err := f.root.Stat(p); {
	case err == nil && !old.Mode().IsRegular():
		return nil, fs.ErrPermission
	case err == nil:
		mode = old.Mode().Perm()
	}
	if d, err := f.root.Stat(path.Dir(p)); err != nil {
		return nil, err
	} else if !d.IsDir() {
		return nil, fs.ErrNotExist
	}
	tmp := incomingDir + "/" + strconv.FormatInt(time.Now().UnixNano(), 10) + "-" + strconv.FormatInt(f.n.Add(1), 10)
	file, err := f.root.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return nil, err
	}
	b, _ := ctx.Value(bodyKey{}).(*body)
	return &saving{File: file, in: f, tmp: tmp, to: p, from: b}, nil
}

// plain is a file or folder opened to be read. It doesn't say how much space
// is left on the disk (RFC 4331): a Mac that is told takes a minute and a half
// to open the drive.
type plain struct {
	*os.File
	in   *folder
	path string
}

func (p *plain) Readdir(n int) ([]fs.FileInfo, error) {
	es, err := p.File.Readdir(n)
	kept := es[:0]
	for _, e := range es {
		if p.path == "." && own(e.Name()) {
			continue
		}
		// A link that leads outside can't be opened, so it isn't shown.
		if e.Mode()&fs.ModeSymlink != 0 {
			if _, err := p.in.root.Stat(path.Join(p.path, e.Name())); err != nil {
				continue
			}
		}
		kept = append(kept, e)
	}
	return kept, err
}

// saving is a file on its way in.
type saving struct {
	*os.File
	in      *folder
	tmp, to string
	from    *body // nil when it is copied from another file here
	bad     bool
}

func (s *saving) Write(b []byte) (int, error) {
	n, err := s.File.Write(b)
	s.bad = s.bad || err != nil
	return n, err
}

var errBrokeOff = errors.New("files: the save broke off")

// Close puts the file in place if all of it came.
func (s *saving) Close() error {
	ok := !s.bad && (s.from == nil || s.from.whole)
	err := errBrokeOff
	if ok {
		err = s.File.Sync()
	}
	if cerr := s.File.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = s.in.keepOld(s.to)
	}
	if err == nil {
		err = s.in.root.Rename(s.tmp, s.to)
	}
	if err != nil {
		_ = s.in.root.Remove(s.tmp)
	}
	return err
}

// body notices whether a request's body came to its proper end.
type body struct {
	io.ReadCloser
	whole bool
}

type bodyKey struct{}

func (b *body) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF {
		b.whole = true
	}
	return n, err
}
