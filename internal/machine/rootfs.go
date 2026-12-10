package machine

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
)

// Guest rootfs support. When Machine.Root names a host directory,
// that directory is the guest's "/": every guest path a syscall or
// the loader resolves goes through resolveGuest, which walks the
// path component by component inside the root, following symlinks
// the way the kernel does — an absolute symlink target restarts at
// the guest root, a relative one continues from the link's parent
// directory, and ".." at the guest root stays at the guest root, so
// no guest path can name a host file outside the root.
//
// The guest working directory is tracked separately from the host's
// (Machine.cwd, a guest-absolute path) because the host process
// never chdirs into the root. When Root is empty none of this
// applies: guest paths pass through to the host unchanged, as
// before.

const eloop = ^uint64(39) // -40

// guestCwdPath returns the guest working directory.
func (m *Machine) guestCwdPath() string {
	if m.cwd == "" {
		return "/"
	}
	return m.cwd
}

// splitPath splits a slash path into its components, dropping empty
// and "." components but keeping ".." for the walker to apply.
func splitPath(p string) []string {
	var out []string
	for _, c := range strings.Split(p, "/") {
		if c != "" && c != "." {
			out = append(out, c)
		}
	}
	return out
}

// resolveGuest translates a guest path to a host path inside
// m.Root. base is the guest-absolute directory a relative path
// starts from (the guest cwd, or a directory descriptor's guest
// path). followFinal says whether a symlink in the final component
// is followed; intermediate symlinks are always followed. The
// returned guest path is the fully resolved guest-absolute path
// (after symlink expansion), which is what chdir records and what
// a directory descriptor remembers for later relative opens.
//
// A path that does not exist is not an error here: resolution stops
// following links at the first missing component and appends the
// rest lexically, so the caller's open/stat reports ENOENT itself.
func (m *Machine) resolveGuest(base, guestPath string, followFinal bool) (hostPath, resolved string, err error) {
	var cur []string // resolved guest components so far
	var pending []string
	if strings.HasPrefix(guestPath, "/") {
		pending = splitPath(guestPath)
	} else {
		cur = splitPath(base)
		pending = splitPath(guestPath)
	}
	links := 0
	for len(pending) > 0 {
		comp := pending[0]
		pending = pending[1:]
		final := len(pending) == 0
		if comp == ".." {
			if len(cur) > 0 {
				cur = cur[:len(cur)-1]
			}
			continue
		}
		host := filepath.Join(m.Root, filepath.Join(append(append([]string{}, cur...), comp)...))
		info, lerr := os.Lstat(host)
		if lerr == nil && info.Mode()&os.ModeSymlink != 0 && (!final || followFinal) {
			links++
			if links > 40 {
				return "", "", syscall.ELOOP
			}
			target, rerr := os.Readlink(host)
			if rerr != nil {
				return "", "", rerr
			}
			if strings.HasPrefix(target, "/") {
				cur = cur[:0]
			}
			// A relative target continues from the link's parent,
			// which is cur before the link component is added.
			pending = append(splitPath(target), pending...)
			continue
		}
		cur = append(cur, comp)
		if lerr != nil && !final {
			// Missing intermediate component: nothing below it
			// can be a symlink, so finish lexically.
			for _, rest := range pending {
				if rest == ".." {
					if len(cur) > 0 {
						cur = cur[:len(cur)-1]
					}
					continue
				}
				cur = append(cur, rest)
			}
			break
		}
	}
	resolved = "/" + path.Join(cur...)
	if len(cur) == 0 {
		resolved = "/"
	}
	hostPath = filepath.Join(m.Root, filepath.FromSlash(resolved))
	return hostPath, resolved, nil
}

// dirfdBase returns the guest directory a relative path resolves
// against: the guest cwd for AT_FDCWD, or the guest path recorded
// on a directory descriptor. It also returns the host directory for
// the no-root passthrough mode.
func (m *Machine) dirfdBase(dirfd uint64) (guestBase, hostBase string, ret uint64) {
	if dirfd == atFDCWD {
		if m.Root != "" {
			return m.guestCwdPath(), "", 0
		}
		cwd, err := os.Getwd()
		if err != nil {
			return "", "", eio
		}
		return "", cwd, 0
	}
	d := m.desc(dirfd)
	if d == nil || d.kind != descFile {
		return "", "", ebadf
	}
	if m.Root != "" {
		if d.guestPath == "" {
			return "", "", ebadf
		}
		return d.guestPath, "", 0
	}
	return "", d.file.Name(), 0
}

// translatePath is the one entry point the syscall layer uses: it
// turns (dirfd, guest path) into a host path, honouring the guest
// root when one is set and passing the path through to the host
// when it is not. resolved receives the guest-absolute resolved
// path in root mode ("" otherwise).
func (m *Machine) translatePath(dirfd uint64, guestPath string, followFinal bool) (hostPath, resolved string, ret uint64) {
	if m.Root == "" && dirfd == atFDCWD {
		return guestPath, "", 0
	}
	guestBase, hostBase, r := m.dirfdBase(dirfd)
	if r != 0 {
		return "", "", r
	}
	if m.Root == "" {
		if strings.HasPrefix(guestPath, "/") {
			return guestPath, "", 0
		}
		return filepath.Join(hostBase, guestPath), "", 0
	}
	host, res, err := m.resolveGuest(guestBase, guestPath, followFinal)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return "", "", eloop
		}
		return "", "", errnoRet(err)
	}
	return host, res, 0
}

// HostPath resolves a guest-absolute (or cwd-relative) path to its
// host path inside the root, following symlinks. The CLI uses it to
// find the program and its interpreter before the guest starts.
// Without a root it returns the path unchanged.
func (m *Machine) HostPath(guestPath string) (string, error) {
	if m.Root == "" {
		return guestPath, nil
	}
	host, _, err := m.resolveGuest(m.guestCwdPath(), guestPath, true)
	return host, err
}
