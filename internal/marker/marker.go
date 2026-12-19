// Package marker manages the svcs install-ID file.
//
// Owns: install-id file read and no-replace publish, mode-0700 enforcement on
// the state dir, and the syncs that make the ID and its directories durable.
// Does NOT own: plist marker-tuple parsing (lands in M3), launchctl, rendering.
package marker

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

const (
	installIDFile = "install-id"
	requiredMode  = fs.FileMode(0o700)
)

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// Store reads and persists the install ID under a single state directory.
//
// The state directory is enforced at mode 0700: if it exists with a different
// mode, InstallID returns an error rather than weakening the user's filesystem
// permissions silently. This protects the wrappers that will eventually live
// alongside install-id and contain op:// references.
type Store struct {
	dir  string
	root string
}

// New returns a Store for the state directory dir. root is the durability
// root: a directory that existed durably before svcs ran and a strict
// ancestor of dir. Neither is touched until InstallID runs.
func New(dir, root string) *Store {
	return &Store{dir: dir, root: root}
}

// Test-only seams. Production never reassigns them.
var (
	// afterAbsentRead runs once the install-id read has found no file.
	afterAbsentRead = func() {}
	// afterCreate runs just after the temp's write and sync.
	afterCreate = func() {}
	// syncEntry persists the entry at path: a plain fsync, or with full
	// set, (*os.File).Sync, which is F_FULLFSYNC on darwin.
	syncEntry = func(path string, full bool) error {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		if full {
			return f.Sync()
		}
		if err := syscall.Fsync(int(f.Fd())); err != nil {
			return &fs.PathError{Op: "fsync", Path: path, Err: err}
		}
		return nil
	}
)

// InstallID returns the persisted UUID, generating and persisting one on the
// first call. The state directory is created at mode 0700 if missing.
//
// install-id is absent or valid at every instant. A new ID is written to a
// private temp, synced, and linked into place, and a link never replaces an
// existing ID, so concurrent first uses all return the one linked ID. A
// corrupt file is reported and kept: only a person can tell an interrupted
// first use from an ID that installed plists carry. Before any ID returns,
// InstallID syncs every directory from the state dir up to the root, so the
// ID and each directory that names it are durable before a plist carries it.
// A failed sync returns an error and no ID.
func (s *Store) InstallID() (string, error) {
	chain, err := s.durableChain()
	if err != nil {
		return "", err
	}
	if err := s.ensureDir(); err != nil {
		return "", err
	}

	idPath := filepath.Join(s.dir, installIDFile)
	id, found, err := readID(idPath)
	if err != nil {
		return "", err
	}
	if !found {
		afterAbsentRead()
		if id, err = s.create(idPath); err != nil {
			return "", err
		}
	}
	if err := syncChain(chain); err != nil {
		return "", err
	}
	return id, nil
}

// durableChain returns the directories that syncChain syncs: the state dir
// and each of its parents up to and including the root, deepest first. The
// root must be an existing directory and a strict ancestor of the state dir,
// checked before ensureDir can create anything.
func (s *Store) durableChain() ([]string, error) {
	dir, root := filepath.Clean(s.dir), filepath.Clean(s.root)
	notAncestor := fmt.Errorf("durability root %s is not a strict ancestor of state dir %s", s.root, s.dir)
	var chain []string
	for d := dir; d != root; {
		chain = append(chain, d)
		parent := filepath.Dir(d)
		if parent == d {
			return nil, notAncestor
		}
		d = parent
	}
	if len(chain) == 0 {
		return nil, notAncestor
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("durability root: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("durability root %s is not a directory", root)
	}
	return append(chain, root), nil
}

// ExistingID reads without initializing or changing the installation.
func ExistingID(dir string) (string, bool, error) {
	return readID(filepath.Join(dir, installIDFile))
}

// readID reads install-id. found is false only when the file does not exist.
// Any content that is not a UUID4 after trimming is a corrupt-ID error.
func readID(idPath string) (id string, found bool, err error) {
	data, err := os.ReadFile(idPath)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read install-id: %w", err)
	}
	id = strings.TrimSpace(string(data))
	if !uuidRe.MatchString(id) {
		return "", true, fmt.Errorf("install-id at %s is corrupt (not a UUID4): %q", idPath, id)
	}
	return id, true, nil
}

// create publishes a new ID at idPath without replacing anything, and
// returns the ID that idPath then holds: its own, or the ID of an
// initializer that linked first. The temp is always removed. A temp left by
// another process is never touched, since it may be a live initializer's.
func (s *Store) create(idPath string) (string, error) {
	id, err := newUUID4()
	if err != nil {
		return "", fmt.Errorf("generate install-id: %w", err)
	}
	tmpPath, err := writeTemp(s.dir, id)
	if tmpPath != "" {
		defer os.Remove(tmpPath)
	}
	if err != nil {
		return "", err
	}

	err = os.Link(tmpPath, idPath)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("publish install-id: %w", err)
	}
	// Another initializer linked first: its ID is the one.
	winner, found, err := readID(idPath)
	if err != nil {
		return "", err
	}
	if !found {
		return "", fmt.Errorf("read install-id: %s disappeared after another initializer linked it", idPath)
	}
	return winner, nil
}

// writeTemp writes id, with no newline, to a new private temp in dir, syncs
// it and closes it, so its content is durable before any name shows it. It
// returns the temp's path whenever the temp exists, so the caller can remove
// it on every path.
func writeTemp(dir, id string) (string, error) {
	f, tmpPath, err := createTemp(dir)
	if err != nil {
		return "", fmt.Errorf("create install-id temp: %w", err)
	}
	if _, err := f.Write([]byte(id)); err != nil {
		_ = f.Close()
		return tmpPath, fmt.Errorf("write install-id temp: %w", err)
	}
	if err := syncEntry(tmpPath, true); err != nil {
		_ = f.Close()
		return tmpPath, fmt.Errorf("sync install-id temp: %w", err)
	}
	afterCreate()
	if err := f.Close(); err != nil {
		return tmpPath, fmt.Errorf("close install-id temp: %w", err)
	}
	return tmpPath, nil
}

// createTemp creates .install-id.tmp-<pid>-<16 random hex> in dir, exclusive
// and private, and picks another name while one exists.
func createTemp(dir string) (*os.File, string, error) {
	for {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			return nil, "", err
		}
		tmpPath := filepath.Join(dir, fmt.Sprintf(".install-id.tmp-%d-%s", os.Getpid(), hex.EncodeToString(b[:])))
		f, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			return f, tmpPath, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, "", err
		}
	}
}

// syncChain gives each directory of chain a plain fsync, deepest first, then
// gives the root, chain's last entry, one full flush. The flush carries every
// entry synced before it to permanent storage.
func syncChain(chain []string) error {
	for _, d := range chain {
		if err := syncEntry(d, false); err != nil {
			return fmt.Errorf("sync install-id directory: %w", err)
		}
	}
	if err := syncEntry(chain[len(chain)-1], true); err != nil {
		return fmt.Errorf("flush install-id root: %w", err)
	}
	return nil
}

func (s *Store) ensureDir() error {
	info, err := os.Stat(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(s.dir, requiredMode); err != nil {
			return fmt.Errorf("create state dir %s: %w", s.dir, err)
		}
		// MkdirAll respects umask; force 0700 explicitly.
		return os.Chmod(s.dir, requiredMode)
	}
	if err != nil {
		return fmt.Errorf("stat state dir %s: %w", s.dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("state path %s exists but is not a directory", s.dir)
	}
	if mode := info.Mode().Perm(); mode != requiredMode {
		return fmt.Errorf("state dir %s has mode %o; required 0700 (refusing to weaken)", s.dir, mode)
	}
	return nil
}

func newUUID4() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant RFC 4122
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
