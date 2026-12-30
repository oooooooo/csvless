package tui

import (
	"errors"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ErrReadOnly is a save refused because the file has no write
// permission. Renaming over a file needs only the directory's, so without
// this check a save replaced a read-only file without a word; like vim's
// "add ! to override", the user is asked first (see handleSaveResult).
var ErrReadOnly = errors.New("read-only")

// ErrHardLinked is a save refused because the file has another name (a
// hard link). A save puts a new file at the path it writes, so the other
// names would go on holding the old contents; the user is asked first,
// as for ErrReadOnly. Writing the file in place instead would keep the
// names together, but this session's mmap of it would then change under
// it (see startSave).
var ErrHardLinked = errors.New("has other hard links")

// readLink is os.Readlink, a variable so tests can make a link report
// what no Linux file system will.
var readLink = os.Readlink

// errEmptyLink is a symlink to an empty path, which a FUSE or NTFS file
// system can report though Linux won't make one.
var errEmptyLink = errors.New("symbolic link to an empty path")

// errLinkLoop is a save to a symlink chain that never reaches a file.
var errLinkLoop = errors.New("too many levels of symbolic links")

// syncFile and syncDir are variables so tests can watch when they run.
var (
	syncFile = (*os.File).Sync
	syncDir  = syncDirectory
)

// renameFile is os.Rename, a variable so tests can have it refused.
var renameFile = os.Rename

// linkTarget is the path a save to path writes: path itself, or, when
// path is a symlink, the path at the end of its chain, which need not
// exist (a dangling link names the file to create, as in vim). Renaming
// over the link would put a plain file in its place and leave the file it
// points at as it was. Each link is relative to its own directory; it is
// joined without cleaning, since ".." after a directory symlink is not
// the directory before it.
func linkTarget(path string) (string, error) {
	start := path
	for range 255 {
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&fs.ModeSymlink == 0 {
			return path, nil
		}
		dest, err := readLink(path)
		if err != nil {
			return "", err
		}
		if dest == "" {
			return "", &fs.PathError{Op: "readlink", Path: path, Err: errEmptyLink}
		}
		switch {
		case filepath.IsAbs(dest), filepath.VolumeName(dest) != "":
		case os.IsPathSeparator(dest[0]):
			// Windows's "\data.csv": from the root of the link's drive.
			dest = filepath.VolumeName(path) + dest
		default:
			dest = rawDir(path) + dest
		}
		path = dest
	}
	return "", &fs.PathError{Op: "save", Path: start, Err: errLinkLoop}
}

// rawDir is path's directory part, separator included ("" for none),
// without the cleaning filepath.Dir does: in "dl/../data.csv" from a
// link reached through the directory symlink dl, ".." is the parent of
// dl's target, and cleaning it away names dl's own parent instead.
func rawDir(path string) string {
	return path[:strings.LastIndexAny(path, pathSeparators)+1]
}

// dirOf is rawDir as a directory to open: "." for none, and without the
// trailing separator unless it is a root ("/", `C:\`).
func dirOf(path string) string {
	dir := rawDir(path)
	switch {
	case dir == "":
		return "."
	case dir == filepath.VolumeName(dir):
		// "C:" from "C:data.csv": drive C's current directory.
		return dir
	case len(dir) > 1 && dir != filepath.VolumeName(dir)+dir[len(dir)-1:]:
		return dir[:len(dir)-1]
	}
	return dir
}

// createSaveTemp creates the temp file a save of path writes and renames
// over it, in path's directory. With no file at path it is created 0666,
// so the kernel applies the umask (or the directory's default ACL) as for
// any new file; os.CreateTemp's 0600 is what every new file got before.
// Over a file it is 0600 while it is written, as the file's contents may
// be private (Windows: with the file's ACL, see createTemp), and replace
// gives it the file's mode and owner.
func createSaveTemp(path string) (*os.File, error) {
	perm := os.FileMode(0o600)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		perm = 0o666
	}
	dir := rawDir(path)
	for range 10000 {
		name := dir + ".csvless-save-" + strconv.FormatUint(rand.Uint64(), 36)
		f, err := createTemp(name, perm, path)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		return f, err
	}
	return nil, &fs.PathError{Op: "createtemp", Path: path, Err: fs.ErrExist}
}
