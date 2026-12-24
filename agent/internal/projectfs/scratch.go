package projectfs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// PrivateScratch is a directory of the agent's own beside the roots store
// (os.UserConfigDir()/kpv/<name>/, handed out by OpenPrivateScratch), for
// short-lived files the agent must hand to a container runtime by path: the
// connectivity probe's env file and its build context (#25). Being inside
// the store's directory is what keeps it outside every root, by the same
// rule as PrivateFile and PrivateTree: a directory holding the store cannot
// be authorized.
//
// It is the one part of this package that answers a path rather than bytes,
// and that is the whole reason it exists: `docker run --env-file <path>` and
// `docker build <context>` take a path, so bytes are not enough. The path it
// answers is always inside its own directory and is built from names this
// package checked, never from a request value: a caller passes one plain
// name per file or directory, and anything else is KindInvalid. The
// directory, like a PrivateTree's, is made 0700 on every write whatever the
// umask, its files are 0600, and a scratch directory that is a symbolic link
// or not a directory is never gone through.
//
// Nothing here is read back: a caller writes, hands the path to the one
// package that may start a process, and removes it again. Its owner
// serializes what it does with the names it chose.
type PrivateScratch struct {
	mutex sync.Mutex
	dir   string
}

// OpenPrivateScratch returns the scratch directory called name beside roots'
// store, or nil when the roots have no store, in which case its owner has
// nowhere private to write and says so rather than writing anywhere else.
// name is one plain name, not the roots store's own; anything else is
// KindInvalid. Nothing is made until the first write. It is a function and
// not a method of Roots for the reason OpenPrivateFile gives.
func OpenPrivateScratch(r *Roots, name string) (*PrivateScratch, error) {
	if r == nil {
		return nil, &PathError{Op: "store", Kind: KindInvalid, Message: "a private scratch directory needs the roots it sits beside"}
	}
	if !plainPrivateName(name) {
		return nil, &PathError{Op: "store", Kind: KindInvalid, Message: "a private scratch directory is one plain name"}
	}
	if r.store == nil {
		return nil, nil
	}
	if name == filepath.Base(r.store.file) {
		return nil, &PathError{Op: "store", Kind: KindInvalid, Message: "the roots store is not handed out"}
	}
	return &PrivateScratch{dir: filepath.Join(filepath.Dir(r.store.file), name)}, nil
}

// WriteFile writes body as the file called name in the scratch directory,
// 0600 in a 0700 directory, and answers its absolute path. An existing file
// of that name is replaced. name is one plain name that is not a moved-aside
// one; anything else is KindInvalid, and a failure is KindIO naming no path.
func (s *PrivateScratch) WriteFile(name string, body []byte) (string, error) {
	if err := s.checkName(name); err != nil {
		return "", err
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if err := s.makeDirectory(s.dir); err != nil {
		return "", err
	}
	file := filepath.Join(s.dir, name)
	if err := s.writeFile(file, body); err != nil {
		return "", err
	}
	return file, nil
}

// MakeDirectory makes the subdirectory called name holding exactly files,
// 0700 with 0600 files, and answers its absolute path: a build context, whose
// every byte this package wrote. Each key of files is one plain name too. An
// existing subdirectory of that name is removed first, so the directory holds
// those files and nothing else. A failure is KindIO naming no path, and
// nothing of a failed call is left behind.
func (s *PrivateScratch) MakeDirectory(name string, files map[string][]byte) (string, error) {
	if err := s.checkName(name); err != nil {
		return "", err
	}
	for file := range files {
		if err := s.checkName(file); err != nil {
			return "", err
		}
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if err := s.makeDirectory(s.dir); err != nil {
		return "", err
	}
	directory := filepath.Join(s.dir, name)
	if err := s.removeAll(directory); err != nil {
		return "", err
	}
	if err := s.makeDirectory(directory); err != nil {
		return "", err
	}
	for file, body := range files {
		if err := s.writeFile(filepath.Join(directory, file), body); err != nil {
			_ = s.removeAll(directory)
			return "", err
		}
	}
	return directory, nil
}

// Remove removes the file or subdirectory called name, with everything in it;
// one that is not there is no error. Its error is KindInvalid for a name
// WriteFile refuses, KindIO otherwise, and names no path.
func (s *PrivateScratch) Remove(name string) error {
	if err := s.checkName(name); err != nil {
		return err
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if err := plainDirectory(s.dir); err != nil {
		return err
	}
	return s.removeAll(filepath.Join(s.dir, name))
}

// checkName is the name rule WriteFile, MakeDirectory and Remove share: one
// plain name, not a moved-aside one, so nothing a caller passes can leave the
// scratch directory or name a hidden file of a write.
func (s *PrivateScratch) checkName(name string) error {
	if !plainPrivateName(name) || strings.Contains(name, corruptMarker) {
		return &PathError{Op: "store", Kind: KindInvalid, Message: "a private scratch name is one plain name"}
	}
	return nil
}

// makeDirectory makes directory and gives it, and the store directory above
// the scratch, their mode whatever the umask left. A link at the scratch
// directory is refused before MkdirAll or Chmod, which would follow it.
func (s *PrivateScratch) makeDirectory(directory string) error {
	if err := plainDirectory(s.dir); err != nil {
		return err
	}
	if err := plainDirectory(directory); err != nil {
		return err
	}
	if err := os.MkdirAll(directory, storeDirectoryMode); err != nil {
		return scratchFailure("the scratch directory could not be made", err)
	}
	if err := os.Chmod(filepath.Dir(s.dir), storeDirectoryMode); err != nil {
		return scratchFailure("the store's directory could not be given its mode", err)
	}
	if err := plainDirectory(directory); err != nil {
		return err
	}
	if err := os.Chmod(directory, storeDirectoryMode); err != nil {
		return scratchFailure("the scratch directory could not be given its mode", err)
	}
	return nil
}

// writeFile writes body as a fresh 0600 file at file, replacing whatever was
// there. It is O_EXCL on a hidden temporary and then a rename, as the private
// file's own write is, so a reader never sees a half-written file and no
// existing file is opened and followed.
func (s *PrivateScratch) writeFile(file string, body []byte) error {
	temporary := filepath.Join(filepath.Dir(file), "."+filepath.Base(file)+".tmp")
	if err := os.Remove(temporary); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return scratchFailure("the scratch file could not be written", err)
	}
	handle, err := os.OpenFile(temporary, os.O_RDWR|os.O_CREATE|os.O_EXCL, storeFileMode)
	if err != nil {
		return scratchFailure("the scratch file could not be written", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = handle.Close()
			_ = os.Remove(temporary)
		}
	}()
	if _, err := handle.Write(body); err != nil {
		return scratchFailure("the scratch file could not be written", err)
	}
	if err := handle.Chmod(storeFileMode); err != nil {
		return scratchFailure("the scratch file could not be given its mode", err)
	}
	if err := handle.Sync(); err != nil {
		return scratchFailure("the scratch file could not be written", err)
	}
	if err := handle.Close(); err != nil {
		return scratchFailure("the scratch file could not be written", err)
	}
	committed = true
	if err := os.Rename(temporary, file); err != nil {
		_ = os.Remove(temporary)
		return scratchFailure("the scratch file could not be written", err)
	}
	return nil
}

// removeAll removes path and everything under it. It refuses to go through a
// scratch directory that is a link, for the reason the type's comment gives.
func (s *PrivateScratch) removeAll(path string) error {
	if err := plainDirectory(s.dir); err != nil {
		return err
	}
	if err := os.RemoveAll(path); err != nil {
		return scratchFailure("the scratch file could not be removed", err)
	}
	return nil
}

func scratchFailure(message string, err error) error {
	return &PathError{Op: "store", Kind: KindIO, Message: message, Err: err}
}
