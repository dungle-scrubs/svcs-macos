// Owns: the install-ID initialization tests of fleet#64 section 5.10:
// races, kills and the durable sync chain, with child-process initializers.
// Does NOT own: the basic create, stable and mode tests (marker_test.go).
package marker

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// childEnv switches the test binary into initializer mode. A child reads
// its childConfig from this variable, runs one InstallID call and exits.
const childEnv = "SVCS_MARKER_INIT_CHILD"

// childTimeout bounds each wait on a child's output so that a hang fails
// the test. It orders nothing: every ordering is a handshake.
const childTimeout = 2 * time.Minute

// knownID is a valid UUID4 that the tests seed by hand.
const knownID = "3f2b8c1e-9a4d-4e6f-8b7a-1c2d3e4f5a6b"

var tempNameRe = regexp.MustCompile(`^\.install-id\.tmp-([0-9]+)-[0-9a-f]{16}$`)

func TestMain(m *testing.M) {
	if config := os.Getenv(childEnv); config != "" {
		os.Exit(runChild(config))
	}
	os.Exit(m.Run())
}

// childConfig is what one child initializer does.
type childConfig struct {
	Dir  string
	Root string
	// Record, when set, is the file the child appends each syncEntry call
	// to, then its return.
	Record string
	// Gate holds the child before InstallID: it prints "ready" and waits
	// for a line on stdin.
	Gate bool
	// Hold holds the child at afterAbsentRead: it prints "held" and waits
	// for a line on stdin.
	Hold bool
	// Kill makes the child print "killing" at afterCreate and SIGKILL
	// itself.
	Kill bool
}

// syncEvent is one entry of a sync record: a syncEntry call, or the
// InstallID return that ends a child's record.
type syncEvent struct {
	Op   string `json:"op"` // "sync" or "return"
	Path string `json:"path,omitempty"`
	Full bool   `json:"full,omitempty"`
	// Linked is whether install-id existed when the sync ran.
	Linked bool `json:"linked,omitempty"`
	// Data is the synced entry's content, for a regular file.
	Data string `json:"data,omitempty"`
	ID   string `json:"id,omitempty"`
	Err  string `json:"err,omitempty"`
}

// syncKey is the part of a sync event that positions it in the chain.
type syncKey struct {
	Path string
	Full bool
}

func observeSync(idPath, path string, full bool) syncEvent {
	ev := syncEvent{Op: "sync", Path: path, Full: full}
	if _, err := os.Lstat(idPath); err == nil {
		ev.Linked = true
	}
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		if data, err := os.ReadFile(path); err == nil {
			ev.Data = string(data)
		}
	}
	return ev
}

func runChild(config string) int {
	var c childConfig
	if err := json.Unmarshal([]byte(config), &c); err != nil {
		fmt.Fprintf(os.Stderr, "child config: %v\n", err)
		return 2
	}
	in := bufio.NewReader(os.Stdin)
	waitForLine := func() {
		if _, err := in.ReadString('\n'); err != nil {
			fmt.Fprintf(os.Stderr, "child stdin: %v\n", err)
			os.Exit(3)
		}
	}

	var record *os.File
	appendEvent := func(ev syncEvent) {
		line, err := json.Marshal(ev)
		if err == nil {
			_, err = record.Write(append(line, '\n'))
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "child record: %v\n", err)
			os.Exit(4)
		}
	}
	if c.Record != "" {
		f, err := os.OpenFile(c.Record, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			fmt.Fprintf(os.Stderr, "child record: %v\n", err)
			return 4
		}
		record = f
		idPath := filepath.Join(c.Dir, installIDFile)
		realSync := syncEntry
		syncEntry = func(path string, full bool) error {
			appendEvent(observeSync(idPath, path, full))
			return realSync(path, full)
		}
	}
	if c.Hold {
		afterAbsentRead = func() {
			fmt.Println("held")
			waitForLine()
		}
	}
	if c.Kill {
		afterCreate = func() {
			fmt.Println("killing")
			_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			waitForLine()
			os.Exit(5)
		}
	}
	if c.Gate {
		fmt.Println("ready")
		waitForLine()
	}

	id, err := New(c.Dir, c.Root).InstallID()
	if record != nil {
		ev := syncEvent{Op: "return", ID: id}
		if err != nil {
			ev.Err = err.Error()
		}
		appendEvent(ev)
	}
	if err != nil {
		fmt.Printf("err %s\n", strings.ReplaceAll(err.Error(), "\n", " "))
		return 0
	}
	fmt.Printf("id %s\n", id)
	return 0
}

// child is one initializer, running as a re-executed test binary.
type child struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	lines  chan string
	stderr bytes.Buffer
	waited bool
	err    error
}

func startChild(t *testing.T, c childConfig) *child {
	t.Helper()
	config, err := json.Marshal(c)
	if err != nil {
		t.Fatalf("marshal child config: %v", err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("test binary: %v", err)
	}
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), childEnv+"="+string(config))
	ch := &child{cmd: cmd, lines: make(chan string, 16)}
	cmd.Stderr = &ch.stderr
	if ch.stdin, err = cmd.StdinPipe(); err != nil {
		t.Fatalf("child stdin: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("child stdout: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child: %v", err)
	}
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			ch.lines <- scanner.Text()
		}
		close(ch.lines)
	}()
	t.Cleanup(func() {
		if !ch.waited {
			_ = cmd.Process.Kill()
			ch.wait()
		}
	})
	return ch
}

// wait reads the child's stdout to its end, then reaps the child. A child
// that has not finished within childTimeout is killed and reaped, and wait
// returns a timeout error rather than the kill's exit status, so the kill
// never passes for a child's own exit.
func (c *child) wait() error {
	if c.waited {
		return c.err
	}
	done := make(chan error, 1)
	go func() {
		for range c.lines {
		}
		done <- c.cmd.Wait()
	}()
	select {
	case c.err = <-done:
	case <-time.After(childTimeout):
		_ = c.cmd.Process.Kill()
		<-done
		c.err = fmt.Errorf("child %d did not finish within %v and was killed", c.cmd.Process.Pid, childTimeout)
	}
	c.waited = true
	return c.err
}

func (c *child) next(t *testing.T) string {
	t.Helper()
	select {
	case line, ok := <-c.lines:
		if !ok {
			err := c.wait()
			t.Fatalf("child %d exited (%v) before its next line; stderr: %s", c.cmd.Process.Pid, err, c.stderr.String())
		}
		return line
	case <-time.After(childTimeout):
		t.Fatalf("child %d printed nothing within %v", c.cmd.Process.Pid, childTimeout)
	}
	return ""
}

func (c *child) expect(t *testing.T, want string) {
	t.Helper()
	if got := c.next(t); got != want {
		t.Fatalf("child %d printed %q, want %q", c.cmd.Process.Pid, got, want)
	}
}

func (c *child) release(t *testing.T) {
	t.Helper()
	if _, err := io.WriteString(c.stdin, "go\n"); err != nil {
		t.Fatalf("release child %d: %v", c.cmd.Process.Pid, err)
	}
}

// resultID returns the ID the child's InstallID call returned.
func (c *child) resultID(t *testing.T) string {
	t.Helper()
	line := c.next(t)
	if err := c.wait(); err != nil {
		t.Fatalf("child %d: %v; stderr: %s", c.cmd.Process.Pid, err, c.stderr.String())
	}
	id, ok := strings.CutPrefix(line, "id ")
	if !ok {
		t.Fatalf("child %d: InstallID did not return an ID: %s", c.cmd.Process.Pid, line)
	}
	return id
}

func readRecord(t *testing.T, path string) []syncEvent {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read sync record: %v", err)
	}
	var events []syncEvent
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var ev syncEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("sync record line %q: %v", line, err)
		}
		events = append(events, ev)
	}
	return events
}

// setSyncEntry replaces syncEntry for one test. It records each call, then
// asks inject for an error to return; nil runs the real sync.
func setSyncEntry(t *testing.T, idPath string, inject func(i int, ev syncEvent) error) *[]syncEvent {
	t.Helper()
	realSync := syncEntry
	events := &[]syncEvent{}
	syncEntry = func(path string, full bool) error {
		ev := observeSync(idPath, path, full)
		*events = append(*events, ev)
		if inject != nil {
			if err := inject(len(*events)-1, ev); err != nil {
				return err
			}
		}
		return realSync(path, full)
	}
	t.Cleanup(func() { syncEntry = realSync })
	return events
}

func keysOf(events []syncEvent) []syncKey {
	keys := make([]syncKey, 0, len(events))
	for _, ev := range events {
		keys = append(keys, syncKey{Path: ev.Path, Full: ev.Full})
	}
	return keys
}

// chainUnder is test 4's chain: root/a/b/state, none of which exists yet,
// and the record step 7 makes of it: plain syncs of state, b, a and root,
// then the root's full sync.
func chainUnder(root string) (dir string, chain []syncKey) {
	a := filepath.Join(root, "a")
	b := filepath.Join(a, "b")
	dir = filepath.Join(b, "state")
	return dir, []syncKey{
		{Path: dir}, {Path: b}, {Path: a}, {Path: root},
		{Path: root, Full: true},
	}
}

// isOwnTemp reports whether ev is a full sync of a temp this process made.
func isOwnTemp(ev syncEvent, dir string) bool {
	m := tempNameRe.FindStringSubmatch(filepath.Base(ev.Path))
	return m != nil && filepath.Dir(ev.Path) == dir && m[1] == strconv.Itoa(os.Getpid()) && ev.Full
}

// isTemp reports whether ev is a full sync of a temp made by any process.
func isTemp(ev syncEvent, dir string) bool {
	return tempNameRe.MatchString(filepath.Base(ev.Path)) && filepath.Dir(ev.Path) == dir && ev.Full
}

func assertNoTemps(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read state dir: %v", err)
	}
	for _, e := range entries {
		if tempNameRe.MatchString(e.Name()) {
			t.Errorf("temp %s is left in the state dir", e.Name())
		}
	}
}

// fileState is what "never rewritten" compares: bytes, inode and mtime.
type fileState struct {
	data  []byte
	ino   uint64
	mtime time.Time
}

func snapshot(t *testing.T, path string) fileState {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return fileState{data: data, ino: uint64(info.Sys().(*syscall.Stat_t).Ino), mtime: info.ModTime()}
}

func assertUnchanged(t *testing.T, path string, before fileState, when string) {
	t.Helper()
	after := snapshot(t, path)
	if !bytes.Equal(after.data, before.data) {
		t.Errorf("%s: %s changed from %q to %q", when, filepath.Base(path), before.data, after.data)
	}
	if after.ino != before.ino {
		t.Errorf("%s: %s inode changed from %d to %d", when, filepath.Base(path), before.ino, after.ino)
	}
	if !after.mtime.Equal(before.mtime) {
		t.Errorf("%s: %s mtime changed from %v to %v", when, filepath.Base(path), before.mtime, after.mtime)
	}
}

// seedFile writes data at path with an old mtime, so a rewrite shows.
func seedFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatalf("seed %s: %v", path, err)
	}
	old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatalf("age %s: %v", path, err)
	}
}

func mkStateDir(t *testing.T) (root, dir, idPath string) {
	t.Helper()
	root = t.TempDir()
	dir = filepath.Join(root, "svcs")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("setup state dir: %v", err)
	}
	return root, dir, filepath.Join(dir, installIDFile)
}

// Test 1: the re-check's interleaving. B read "absent" and paused; A then
// created an ID that is used. B must not replace it.
func TestInstallID_AnExternalInitializerNeverReplacesAUsedID(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "svcs")
	idPath := filepath.Join(dir, installIDFile)

	b := startChild(t, childConfig{Dir: dir, Root: root, Hold: true})
	b.expect(t, "held")

	a, err := New(dir, root).InstallID()
	if err != nil {
		t.Fatalf("A: InstallID: %v", err)
	}
	used, err := os.ReadFile(idPath)
	if err != nil {
		t.Fatalf("read A's install-id: %v", err)
	}

	b.release(t)
	got := b.resultID(t)

	after, err := os.ReadFile(idPath)
	if err != nil {
		t.Fatalf("read install-id after B: %v", err)
	}
	if !bytes.Equal(after, used) {
		t.Errorf("B replaced the used ID: install-id went from %q to %q", used, after)
	}
	if got != a {
		t.Errorf("B returned %q, want A's used ID %q", got, a)
	}
}

// Test 2: a child SIGKILLs itself at afterCreate on a fresh directory.
func TestInstallID_AKilledInitializerNeverLeavesAnEmptyFile(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "svcs")
	idPath := filepath.Join(dir, installIDFile)

	c := startChild(t, childConfig{Dir: dir, Root: root, Kill: true})
	c.expect(t, "killing")
	err := c.wait()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("child was not killed: wait returned %v", err)
	}
	if ws, ok := exitErr.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGKILL {
		t.Fatalf("child ended with %v, want SIGKILL", exitErr)
	}

	data, err := os.ReadFile(idPath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		t.Fatalf("read install-id after the kill: %v", err)
	case !testUUIDRe.MatchString(strings.TrimSpace(string(data))):
		t.Errorf("after the kill install-id holds %q, want absent or a valid UUID4", data)
	}

	id, err := New(dir, root).InstallID()
	if err != nil {
		t.Fatalf("a new call after the kill: %v", err)
	}
	if !testUUIDRe.MatchString(id) {
		t.Errorf("a new call after the kill returned %q, want a valid UUID4", id)
	}
}

// Test 3: 16 children all read "absent", then race to create.
func TestInstallID_ConcurrentInitializersConvergeOnOneID(t *testing.T) {
	const initializers = 16
	root := t.TempDir()
	dir := filepath.Join(root, "svcs")
	idPath := filepath.Join(dir, installIDFile)

	children := make([]*child, initializers)
	for i := range children {
		children[i] = startChild(t, childConfig{Dir: dir, Root: root, Hold: true})
	}
	for _, c := range children {
		c.expect(t, "held")
	}
	for _, c := range children {
		c.release(t)
	}
	ids := make([]string, initializers)
	for i, c := range children {
		ids[i] = c.resultID(t)
	}

	distinct := map[string]bool{}
	for _, id := range ids {
		distinct[id] = true
	}
	if len(distinct) != 1 {
		t.Errorf("%d initializers returned %d distinct IDs: %q", initializers, len(distinct), ids)
	}
	data, err := os.ReadFile(idPath)
	if err != nil {
		t.Fatalf("read install-id: %v", err)
	}
	if string(data) != ids[0] {
		t.Errorf("install-id holds %q, want the returned ID %q", data, ids[0])
	}
	assertNoTemps(t, dir)
}

// Test 4: the creating path and the reading path each sync the whole chain
// before InstallID returns.
func TestInstallID_SyncsTheNewChainBeforeReturning(t *testing.T) {
	root := t.TempDir()
	dir, chain := chainUnder(root)
	idPath := filepath.Join(dir, installIDFile)
	events := setSyncEntry(t, idPath, nil)

	id, err := New(dir, root).InstallID()
	got := append([]syncEvent(nil), *events...)
	if err != nil {
		t.Fatalf("creating call: %v", err)
	}
	if len(got) != 1+len(chain) {
		t.Fatalf("creating call recorded %d syncs before it returned, want %d: %+v", len(got), 1+len(chain), got)
	}
	temp := got[0]
	if !isOwnTemp(temp, dir) {
		t.Errorf("first sync is %+v, want the full sync of this process's .install-id.tmp-<pid>-<16 hex> in %s", temp, dir)
	}
	if temp.Linked {
		t.Errorf("install-id existed when the temp was synced, want it linked after the temp's sync")
	}
	if temp.Data != id {
		t.Errorf("temp held %q at its sync, want the returned ID %q with no newline", temp.Data, id)
	}
	if !got[1].Linked {
		t.Errorf("install-id was absent at the sync of %s, want it linked before the chain syncs", got[1].Path)
	}
	if keys := keysOf(got[1:]); !slices.Equal(keys, chain) {
		t.Errorf("creating call synced %+v after the temp, want %+v", keys, chain)
	}
	if info, err := os.Lstat(idPath); err != nil {
		t.Errorf("stat install-id: %v", err)
	} else if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("install-id mode = %o, want 0600", mode)
	}
	assertNoTemps(t, dir)

	*events = nil
	again, err := New(dir, root).InstallID()
	got = append([]syncEvent(nil), *events...)
	if err != nil {
		t.Fatalf("reading call: %v", err)
	}
	if again != id {
		t.Errorf("reading call returned %q, want %q", again, id)
	}
	if keys := keysOf(got); !slices.Equal(keys, chain) {
		t.Errorf("reading call synced %+v before it returned, want %+v", keys, chain)
	}
}

var errInjected = errors.New("injected sync failure")

// Test 5: a failure at each sync position the path executes returns no ID.
func TestInstallID_AFailedSyncReturnsNoID(t *testing.T) {
	type position struct {
		name string
		// want reports whether ev is the sync at this position.
		want func(ev syncEvent, dir string, chain []syncKey) bool
	}
	chainAt := func(i int) func(syncEvent, string, []syncKey) bool {
		return func(ev syncEvent, _ string, chain []syncKey) bool {
			return syncKey{Path: ev.Path, Full: ev.Full} == chain[i]
		}
	}
	chainPositions := []position{
		{"state", chainAt(0)},
		{"b", chainAt(1)},
		{"a", chainAt(2)},
		{"root", chainAt(3)},
		{"root full flush", chainAt(4)},
	}
	creating := append([]position{{"temp", func(ev syncEvent, dir string, _ []syncKey) bool {
		return isOwnTemp(ev, dir)
	}}}, chainPositions...)

	// armed makes syncEntry fail with errInjected at the k-th call since it
	// was armed, and notes whether that call was the wanted position. A k
	// of -1 fails nothing.
	type armed struct {
		k, n    int
		hit, ok bool
	}
	arm := func(a *armed, k int) { a.k, a.n = k, 0 }
	install := func(t *testing.T, idPath, dir string, chain []syncKey, p position, a *armed) {
		setSyncEntry(t, idPath, func(_ int, ev syncEvent) error {
			i := a.n
			a.n++
			if i != a.k {
				return nil
			}
			a.hit, a.ok = true, p.want(ev, dir, chain)
			return errInjected
		})
	}

	for k, p := range creating {
		t.Run("creating/"+p.name, func(t *testing.T) {
			root := t.TempDir()
			dir, chain := chainUnder(root)
			idPath := filepath.Join(dir, installIDFile)
			a := &armed{}
			install(t, idPath, dir, chain, p, a)

			arm(a, k)
			id, err := New(dir, root).InstallID()
			if id != "" || !errors.Is(err, errInjected) {
				t.Errorf("InstallID = %q, %v; want \"\" and the injected failure", id, err)
			}
			if !a.hit {
				t.Errorf("no sync ran at position %d (%s)", k, p.name)
			} else if !a.ok {
				t.Errorf("sync %d was not the %s sync", k, p.name)
			}
			assertNoTemps(t, dir)

			data, readErr := os.ReadFile(idPath)
			linked := ""
			switch {
			case k == 0:
				if !errors.Is(readErr, fs.ErrNotExist) {
					t.Errorf("after a failed temp sync install-id = %q, %v; want absent", data, readErr)
				}
			case readErr != nil:
				t.Errorf("after a failed %s sync install-id is unreadable: %v; want the linked ID", p.name, readErr)
			case !testUUIDRe.MatchString(string(data)):
				t.Errorf("after a failed %s sync install-id holds %q, want the linked valid ID", p.name, data)
			default:
				linked = string(data)
			}

			arm(a, -1)
			next, err := New(dir, root).InstallID()
			if err != nil {
				t.Fatalf("next call: %v", err)
			}
			if !testUUIDRe.MatchString(next) {
				t.Errorf("next call returned %q, want a valid UUID4", next)
			}
			if k > 0 && next != linked {
				t.Errorf("next call returned %q, want the linked ID %q", next, linked)
			}
		})
	}

	for k, p := range chainPositions {
		t.Run("reading/"+p.name, func(t *testing.T) {
			root := t.TempDir()
			dir, chain := chainUnder(root)
			idPath := filepath.Join(dir, installIDFile)
			a := &armed{}
			install(t, idPath, dir, chain, p, a)

			arm(a, -1)
			want, err := New(dir, root).InstallID()
			if err != nil {
				t.Fatalf("creating call: %v", err)
			}
			before := snapshot(t, idPath)

			arm(a, k)
			id, err := New(dir, root).InstallID()
			if id != "" || !errors.Is(err, errInjected) {
				t.Errorf("InstallID = %q, %v; want \"\" and the injected failure", id, err)
			}
			if !a.hit {
				t.Errorf("no sync ran at position %d (%s)", k, p.name)
			} else if !a.ok {
				t.Errorf("sync %d was not the %s sync", k, p.name)
			}
			assertUnchanged(t, idPath, before, "after the failed read")

			arm(a, -1)
			next, err := New(dir, root).InstallID()
			if err != nil {
				t.Fatalf("next call: %v", err)
			}
			if next != want {
				t.Errorf("next call returned %q, want %q", next, want)
			}
		})
	}
}

// Test 6: a race loser and a later reader each sync the chain another
// initializer created.
func TestInstallID_ARaceLoserAndAReaderSyncTheChainToo(t *testing.T) {
	root := t.TempDir()
	records := t.TempDir()
	dir, chain := chainUnder(root)
	recA := filepath.Join(records, "a.jsonl")
	recB := filepath.Join(records, "b.jsonl")
	recC := filepath.Join(records, "c.jsonl")

	a := startChild(t, childConfig{Dir: dir, Root: root, Record: recA, Hold: true})
	a.expect(t, "held")
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatalf("A did not create the state dir before B starts: %v", err)
	}
	b := startChild(t, childConfig{Dir: dir, Root: root, Record: recB, Hold: true})
	b.expect(t, "held")

	a.release(t)
	idA := a.resultID(t)
	b.release(t)
	idB := b.resultID(t)
	if idB != idA {
		t.Errorf("race loser B returned %q, want A's %q", idB, idA)
	}
	c := startChild(t, childConfig{Dir: dir, Root: root, Record: recC})
	idC := c.resultID(t)
	if idC != idA {
		t.Errorf("reader C returned %q, want A's %q", idC, idA)
	}

	wantReturn := syncEvent{Op: "return", ID: idA}
	gotB := readRecord(t, recB)
	if len(gotB) != 1+len(chain)+1 || !isTemp(gotB[0], dir) || !gotB[0].Linked ||
		!slices.Equal(keysOf(gotB[1:len(gotB)-1]), chain) || gotB[len(gotB)-1] != wantReturn {
		t.Errorf("B's record = %+v\nwant B's own temp synced with install-id already linked, then %+v, then %+v", gotB, chain, wantReturn)
	}
	gotC := readRecord(t, recC)
	if len(gotC) != len(chain)+1 || !slices.Equal(keysOf(gotC[:len(gotC)-1]), chain) || gotC[len(gotC)-1] != wantReturn {
		t.Errorf("C's record = %+v\nwant %+v, then %+v", gotC, chain, wantReturn)
	}
	assertNoTemps(t, dir)
}

// Regression: an existing valid ID keeps its bytes, inode and mtime across
// 100 calls and across a concurrent run of 16 initializers.
func TestInstallID_AValidIDIsNeverRewritten(t *testing.T) {
	const initializers = 16
	root, dir, idPath := mkStateDir(t)
	seedFile(t, idPath, knownID+"\n")
	before := snapshot(t, idPath)

	for i := 0; i < 100; i++ {
		id, err := New(dir, root).InstallID()
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		if id != knownID {
			t.Fatalf("call %d returned %q, want %q", i, id, knownID)
		}
	}
	assertUnchanged(t, idPath, before, "after 100 calls")

	children := make([]*child, initializers)
	for i := range children {
		children[i] = startChild(t, childConfig{Dir: dir, Root: root, Gate: true})
	}
	for _, c := range children {
		c.expect(t, "ready")
	}
	for _, c := range children {
		c.release(t)
	}
	for i, c := range children {
		if id := c.resultID(t); id != knownID {
			t.Errorf("initializer %d returned %q, want %q", i, id, knownID)
		}
	}
	assertUnchanged(t, idPath, before, "after the concurrent run")
}

// Regression: a corrupt ID returns today's error and is never repaired.
func TestInstallID_ACorruptIDIsReportedAndKept(t *testing.T) {
	cases := []struct{ name, content string }{
		{"empty", ""},
		{"whitespace-only", " \n\t \n"},
		{"truncated", knownID[:20]},
		{"garbage", "not-a-uuid\x00\xff"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, dir, idPath := mkStateDir(t)
			seedFile(t, idPath, tc.content)
			before := snapshot(t, idPath)
			want := fmt.Sprintf("install-id at %s is corrupt (not a UUID4): %q", idPath, strings.TrimSpace(tc.content))

			for call := 1; call <= 2; call++ {
				id, err := New(dir, root).InstallID()
				if id != "" || err == nil || err.Error() != want {
					t.Errorf("call %d: InstallID = %q, %v; want \"\" and %q", call, id, err, want)
				}
			}
			assertUnchanged(t, idPath, before, "after the corrupt reads")
		})
	}
}

// Regression: a killed initializer's temp neither blocks creation nor is
// read or removed.
func TestInstallID_AStrayTempIsNeitherReadNorRemoved(t *testing.T) {
	root, dir, idPath := mkStateDir(t)
	stray := filepath.Join(dir, ".install-id.tmp-0-0123456789abcdef")
	seedFile(t, stray, knownID)
	before := snapshot(t, stray)

	id, err := New(dir, root).InstallID()
	if err != nil {
		t.Fatalf("InstallID with a stray temp: %v", err)
	}
	if !testUUIDRe.MatchString(id) {
		t.Errorf("InstallID returned %q, want a valid UUID4", id)
	}
	if id == knownID {
		t.Errorf("InstallID returned the stray temp's ID %q", id)
	}
	if data, err := os.ReadFile(idPath); err != nil || string(data) != id {
		t.Errorf("install-id = %q, %v; want %q", data, err, id)
	}
	assertUnchanged(t, stray, before, "after creation")
}

// Step 1: a root that is not an existing strict ancestor of the state dir
// returns an error, and InstallID changes nothing. Every case starts from a
// base that holds one empty 0700 directory, other.
func TestInstallID_RefusesARootThatIsNotAnExistingStrictAncestor(t *testing.T) {
	cases := []struct {
		name      string
		dir, root func(base string) string
	}{
		{"the state dir itself",
			func(base string) string { return filepath.Join(base, "state") },
			func(base string) string { return filepath.Join(base, "state") }},
		// Only the strict-ancestor check refuses this one: the root
		// exists, and the state dir is a valid 0700 directory.
		{"an existing 0700 state dir itself",
			func(base string) string { return filepath.Join(base, "other") },
			func(base string) string { return filepath.Join(base, "other") }},
		{"a sibling",
			func(base string) string { return filepath.Join(base, "state") },
			func(base string) string { return filepath.Join(base, "other") }},
		{"a descendant",
			func(base string) string { return filepath.Join(base, "state") },
			func(base string) string { return filepath.Join(base, "state", "sub") }},
		{"a missing ancestor",
			func(base string) string { return filepath.Join(base, "missing", "state") },
			func(base string) string { return filepath.Join(base, "missing") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			other := filepath.Join(base, "other")
			if err := os.Mkdir(other, 0o700); err != nil {
				t.Fatalf("setup other: %v", err)
			}
			old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
			if err := os.Chtimes(other, old, old); err != nil {
				t.Fatalf("age other: %v", err)
			}
			dir, root := tc.dir(base), tc.root(base)

			id, err := New(dir, root).InstallID()
			if id != "" || err == nil {
				t.Errorf("InstallID = %q, %v; want \"\" and an error", id, err)
			}
			if names := entryNames(t, base); !slices.Equal(names, []string{"other"}) {
				t.Errorf("the base holds %q after InstallID, want only [\"other\"]", names)
			}
			if names := entryNames(t, other); len(names) != 0 {
				t.Errorf("InstallID created %q in other, want nothing", names)
			}
			if info, err := os.Stat(other); err != nil {
				t.Errorf("stat other: %v", err)
			} else {
				if mode := info.Mode().Perm(); mode != 0o700 {
					t.Errorf("other has mode %o after InstallID, want 0700", mode)
				}
				if !info.ModTime().Equal(old) {
					t.Errorf("other's mtime changed from %v to %v", old, info.ModTime())
				}
			}
		})
	}
}

func entryNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}
