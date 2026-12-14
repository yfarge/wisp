package instance

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/client"
	"wisp/lib/client/clienttest"
)

// privatePaths returns wispd's paths in a folder of the test's own, made 0700.
func privatePaths(t *testing.T) client.Paths {
	t.Helper()
	p := clienttest.Paths(t)
	if err := os.Chmod(p.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func acquire(t *testing.T, lock string) *Instance {
	t.Helper()
	i, err := Acquire(lock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = i.Release() })
	return i
}

func TestAcquireTakesTheLock(t *testing.T) {
	p := privatePaths(t)
	acquire(t, p.Lock)
	fi, err := os.Stat(p.Lock)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("lock file mode = %v, want 0600", fi.Mode().Perm())
	}
}

// flock is per open file, so a second open in the same process is refused too.
func TestASecondAcquireIsErrRunning(t *testing.T) {
	p := privatePaths(t)
	acquire(t, p.Lock)
	i, err := Acquire(p.Lock)
	if !errors.Is(err, ErrRunning) {
		t.Fatalf("second Acquire = %v, %v; want ErrRunning", i, err)
	}
}

func TestReleaseLetsTheNextAcquire(t *testing.T) {
	p := privatePaths(t)
	i, err := Acquire(p.Lock)
	if err != nil {
		t.Fatal(err)
	}
	if err := i.Release(); err != nil {
		t.Fatal(err)
	}
	acquire(t, p.Lock)
}

// Deleting the lock file would let a third daemon lock a new file while a
// second still holds the old one.
func TestReleaseKeepsTheLockFile(t *testing.T) {
	p := privatePaths(t)
	i, err := Acquire(p.Lock)
	if err != nil {
		t.Fatal(err)
	}
	if err := i.Release(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.Lock); err != nil {
		t.Errorf("the lock file is gone after Release: %v", err)
	}
}

func TestListenRemovesAStaleSocket(t *testing.T) {
	p := privatePaths(t)
	// A daemon killed with -9 leaves its socket file behind.
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: p.Socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	_ = stale.Close()
	if _, err := os.Lstat(p.Socket); err != nil {
		t.Fatalf("no stale socket to start from: %v", err)
	}

	i := acquire(t, p.Lock)
	ln, err := i.Listen(p.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c, err := net.Dial("unix", p.Socket)
	if err != nil {
		t.Fatalf("dial the new socket: %v", err)
	}
	_ = c.Close()
}

func TestListenRefusesAFileThatIsntASocket(t *testing.T) {
	p := privatePaths(t)
	if err := os.WriteFile(p.Socket, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	i := acquire(t, p.Lock)
	ln, err := i.Listen(p.Socket)
	if err == nil {
		_ = ln.Close()
		t.Fatal("Listen replaced a regular file")
	}
	if !strings.Contains(err.Error(), p.Socket) {
		t.Errorf("error %q doesn't name %s", err, p.Socket)
	}
	if data, err := os.ReadFile(p.Socket); err != nil || string(data) != "keep me" {
		t.Errorf("the file changed: %q, %v", data, err)
	}
}

func TestListenMakesTheSocketOwnerOnly(t *testing.T) {
	p := privatePaths(t)
	i := acquire(t, p.Lock)
	ln, err := i.Listen(p.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	fi, err := os.Lstat(p.Socket)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSocket == 0 || fi.Mode().Perm() != 0o600 {
		t.Errorf("socket mode = %v, want a socket at 0600", fi.Mode())
	}
	di, err := os.Stat(p.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm() != 0o700 {
		t.Errorf("folder mode = %v, want 0700", di.Mode().Perm())
	}
}

func TestListenRefusesAFolderOthersCanReach(t *testing.T) {
	p := privatePaths(t)
	if err := os.Chmod(p.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	i := acquire(t, p.Lock)
	ln, err := i.Listen(p.Socket)
	if err == nil {
		_ = ln.Close()
		t.Fatal("Listen accepted a 0755 folder")
	}
	if !strings.Contains(err.Error(), p.Dir) {
		t.Errorf("error %q doesn't name %s", err, p.Dir)
	}
}

func TestListenRefusesAPathOverTheLimit(t *testing.T) {
	p := privatePaths(t)
	i := acquire(t, p.Lock)
	long := filepath.Join(p.Dir, strings.Repeat("s", client.MaxSocketPath)+".sock")
	ln, err := i.Listen(long)
	if err == nil {
		_ = ln.Close()
		t.Fatal("Listen accepted a path over the limit")
	}
	if !strings.Contains(err.Error(), long) {
		t.Errorf("error %q doesn't name the path", err)
	}
}

// wisp db restore holds the lock wispd takes (client.HoldLock): while it
// does, no wispd starts.
func TestALockTheRestoreHoldsIsErrRunning(t *testing.T) {
	p := privatePaths(t)
	held, err := client.HoldLock(p.Lock)
	if err != nil {
		t.Fatal(err)
	}
	if i, err := Acquire(p.Lock); !errors.Is(err, ErrRunning) {
		t.Fatalf("Acquire under a held lock = %v, %v; want ErrRunning", i, err)
	}
	if err := held.Release(); err != nil {
		t.Fatal(err)
	}
	acquire(t, p.Lock)
}
