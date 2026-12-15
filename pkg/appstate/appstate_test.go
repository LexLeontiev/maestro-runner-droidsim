package appstate

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const pkg = "dev.example.app"

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

var apkA = APK{Path: "/data/app/x/base.apk", Size: 10, SHA256: "aaaa"}

func TestSaveRestoreRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name  string
		clone func(src, dst string) error
	}{
		{"clone", CloneTree},
		{"copy", CopyTree},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst := t.TempDir()
			store := &Store{Root: t.TempDir(), Clone: tc.clone, Now: func() time.Time { return time.Unix(100, 0) }}
			prefs := filepath.Join(inst, "data", "data", pkg, "shared_prefs", "login.xml")
			de := filepath.Join(inst, "data", "user_de", "0", pkg, "x")
			write(t, prefs, "user=alice")
			write(t, de, "de")
			if err := os.Symlink("shared_prefs/login.xml", filepath.Join(inst, "data", "data", pkg, "link")); err != nil {
				t.Fatal(err)
			}

			m, err := store.Save(inst, pkg, "logged_in", apkA, "1.2.3")
			if err != nil {
				t.Fatal(err)
			}
			if got := []bool{m.Folders[0].Present, m.Folders[1].Present, m.Folders[2].Present}; got[0] != true || got[1] != true || got[2] != false {
				t.Fatalf("present = %v", got)
			}
			if !m.Created.Equal(time.Unix(100, 0)) || m.DroidsimVersion != "1.2.3" {
				t.Fatalf("manifest = %+v", m)
			}

			// The app changes its data (logs out, writes sdcard data).
			write(t, prefs, "user=")
			sd := filepath.Join(inst, "sdcard", "Android", "data", pkg, "cache.bin")
			write(t, sd, "junk")
			if err := os.RemoveAll(filepath.Join(inst, "data", "user_de", "0", pkg)); err != nil {
				t.Fatal(err)
			}

			if _, err := store.Restore(inst, pkg, "logged_in", apkA); err != nil {
				t.Fatal(err)
			}
			if got := read(t, prefs); got != "user=alice" {
				t.Fatalf("prefs = %q", got)
			}
			if got := read(t, de); got != "de" {
				t.Fatalf("user_de = %q", got)
			}
			if exists(filepath.Join(inst, "sdcard", "Android", "data", pkg)) {
				t.Fatal("sdcard folder absent at save time must be removed on restore")
			}
			if l, err := os.Readlink(filepath.Join(inst, "data", "data", pkg, "link")); err != nil || l != "shared_prefs/login.xml" {
				t.Fatalf("symlink = %q, %v", l, err)
			}
			// Restoring twice works (the snapshot is untouched by the first).
			write(t, prefs, "user=bob")
			if _, err := store.Restore(inst, pkg, "logged_in", apkA); err != nil {
				t.Fatal(err)
			}
			if got := read(t, prefs); got != "user=alice" {
				t.Fatalf("prefs after 2nd restore = %q", got)
			}
			// No staging leftovers.
			entries, err := os.ReadDir(filepath.Join(inst, "data", "data"))
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 {
				t.Fatalf("leftovers in data/data: %v", entries)
			}
		})
	}
}

func TestSaveReplacesOlderSnapshot(t *testing.T) {
	inst := t.TempDir()
	store := &Store{Root: t.TempDir(), Clone: CopyTree}
	prefs := filepath.Join(inst, "data", "data", pkg, "p")
	write(t, prefs, "one")
	if _, err := store.Save(inst, pkg, "s", apkA, ""); err != nil {
		t.Fatal(err)
	}
	write(t, prefs, "two")
	if _, err := store.Save(inst, pkg, "s", apkA, ""); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(store.Path(pkg, "s"), "files", "data", "data", pkg, "p")); got != "two" {
		t.Fatalf("snapshot = %q", got)
	}
	entries, err := os.ReadDir(filepath.Join(store.Root, pkg))
	if err != nil {
		t.Fatal(err)
	}
	if names := entryNames(entries); names != ".lock s" {
		t.Fatalf("entries = %q, want the lock and the snapshot", names)
	}
}

func TestRestoreFailures(t *testing.T) {
	inst := t.TempDir()
	store := &Store{Root: t.TempDir(), Clone: CopyTree}
	prefs := filepath.Join(inst, "data", "data", pkg, "p")
	write(t, prefs, "saved")
	if _, err := store.Save(inst, pkg, "s", apkA, ""); err != nil {
		t.Fatal(err)
	}
	write(t, prefs, "current")

	for _, tc := range []struct {
		name, snap string
		apk        APK
		want       string
		notFound   bool
	}{
		{name: "other build", snap: "s", apk: APK{Size: 10, SHA256: "bbbb"}, want: "different APK build"},
		{name: "other size", snap: "s", apk: APK{Size: 11, SHA256: "aaaa"}, want: "different APK build"},
		{name: "unknown apk", snap: "s", apk: APK{}, want: "APK identity is unknown"},
		{name: "missing", snap: "nope", apk: apkA, want: "run saveAppState: nope first", notFound: true},
		{name: "bad name", snap: "../x", apk: apkA, want: "invalid app state name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := store.Restore(inst, pkg, tc.snap, tc.apk)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if errors.Is(err, ErrNotFound) != tc.notFound {
				t.Fatalf("ErrNotFound = %v", errors.Is(err, ErrNotFound))
			}
			if got := read(t, prefs); got != "current" {
				t.Fatalf("a failed restore changed the data: %q", got)
			}
		})
	}
}

func TestCheckName(t *testing.T) {
	for _, tc := range []struct {
		v  string
		ok bool
	}{
		{"logged_in", true}, {"v1.2-x", true}, {"com.example.app", true},
		{"", false}, {"..", false}, {"a/b", false}, {"a..b", false}, {".hidden", false}, {"a b", false},
	} {
		if err := CheckName("x", tc.v); (err == nil) != tc.ok {
			t.Errorf("CheckName(%q) = %v", tc.v, err)
		}
	}
}

func TestRoot(t *testing.T) {
	old := Dir
	t.Cleanup(func() { Dir = old })
	Dir = ""
	t.Setenv(EnvDir, "/env/dir")
	if got := Root(); got != "/env/dir" {
		t.Fatalf("env Root = %q", got)
	}
	Dir = "/flag/dir"
	if got := Root(); got != "/flag/dir" {
		t.Fatalf("flag Root = %q", got)
	}
	Dir = ""
	t.Setenv(EnvDir, "")
	t.Setenv("HOME", "/home/u")
	if got := Root(); got != filepath.Join("/home/u", ".cache", "maestro-runner", "app-state") {
		t.Fatalf("default Root = %q", got)
	}
}

func TestIdentifyAPK(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "base.apk")
	write(t, p, "abc")
	a, err := IdentifyAPK(p, "/data/app/x/base.apk")
	if err != nil {
		t.Fatal(err)
	}
	if a.SHA256 != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" || a.Size != 3 || a.Path != "/data/app/x/base.apk" {
		t.Fatalf("apk = %+v", a)
	}
	// A rebuilt APK (other content and mtime) gets a new hash, not the cached one.
	write(t, p, "abcd")
	if err := os.Chtimes(p, time.Unix(5, 0), time.Unix(5, 0)); err != nil {
		t.Fatal(err)
	}
	b, err := IdentifyAPK(p, "/data/app/x/base.apk")
	if err != nil {
		t.Fatal(err)
	}
	if SameBuild(a, b) == nil {
		t.Fatal("different builds compare equal")
	}
	if _, err := IdentifyAPK(filepath.Join(dir, "missing.apk"), ""); err == nil {
		t.Fatal("missing APK: no error")
	}
}

func TestCopyTreeRefusesExistingDst(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	if err := CopyTree(src, dst); err == nil {
		t.Fatal("copy over an existing dst: no error")
	}
}

func entryNames(entries []os.DirEntry) string {
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return strings.Join(names, " ")
}

// saved returns an instance with data in all three app folders, saved as
// "s" and then changed to "current".
func saved(t *testing.T, clone func(src, dst string) error) (inst string, store *Store, files []string) {
	t.Helper()
	inst = t.TempDir()
	store = &Store{Root: t.TempDir(), Clone: clone}
	for _, rel := range AppFolders(pkg) {
		files = append(files, filepath.Join(inst, rel, "f"))
	}
	for _, f := range files {
		write(t, f, "saved")
	}
	if _, err := store.Save(inst, pkg, "s", apkA, ""); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		write(t, f, "current")
	}
	return inst, store, files
}

// assertUnchanged checks a failed restore left every folder as it was and
// no stage or old copies behind.
func assertUnchanged(t *testing.T, inst string, files []string) {
	t.Helper()
	for _, f := range files {
		if got := read(t, f); got != "current" {
			t.Fatalf("%s = %q after a failed restore", f, got)
		}
	}
	for _, rel := range AppFolders(pkg) {
		left, _ := filepath.Glob(filepath.Join(inst, rel) + ".*")
		if len(left) > 0 {
			t.Fatalf("leftovers: %v", left)
		}
	}
}

func TestRestoreIsAllOrNothing(t *testing.T) {
	t.Run("second clone fails", func(t *testing.T) {
		inst, store, files := saved(t, CopyTree)
		n := 0
		store.Clone = func(src, dst string) error {
			n++
			if n == 2 {
				return errors.New("disk full")
			}
			return CopyTree(src, dst)
		}
		if _, err := store.Restore(inst, pkg, "s", apkA); err == nil || !strings.Contains(err.Error(), "disk full") {
			t.Fatalf("err = %v", err)
		}
		assertUnchanged(t, inst, files)
	})
	t.Run("third swap fails", func(t *testing.T) {
		inst, store, files := saved(t, CopyTree)
		third := filepath.Join(inst, AppFolders(pkg)[2])
		rename = func(from, to string) error {
			if strings.HasPrefix(from, third+".restore-") {
				return errors.New("rename refused")
			}
			return os.Rename(from, to)
		}
		defer func() { rename = os.Rename }()
		if _, err := store.Restore(inst, pkg, "s", apkA); err == nil || !strings.Contains(err.Error(), "rename refused") {
			t.Fatalf("err = %v", err)
		}
		assertUnchanged(t, inst, files)
	})
}

func TestRestoreRemovesLeftovers(t *testing.T) {
	inst, store, files := saved(t, CopyTree)
	dst := filepath.Join(inst, AppFolders(pkg)[0])
	write(t, filepath.Join(dst+".restore-99999", "junk"), "x")
	write(t, filepath.Join(dst+".old-99999", "junk"), "x")
	if _, err := store.Restore(inst, pkg, "s", apkA); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if got := read(t, f); got != "saved" {
			t.Fatalf("%s = %q", f, got)
		}
	}
	if left, _ := filepath.Glob(dst + ".*"); len(left) > 0 {
		t.Fatalf("leftovers: %v", left)
	}
}

func TestRestoreRefusesSymlinkedSource(t *testing.T) {
	inst, store, files := saved(t, CopyTree)
	src := filepath.Join(store.Path(pkg, "s"), "files", AppFolders(pkg)[1])
	if err := os.RemoveAll(src); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), src); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Restore(inst, pkg, "s", apkA); err == nil || !strings.Contains(err.Error(), "is not a directory") {
		t.Fatalf("err = %v", err)
	}
	assertUnchanged(t, inst, files)
}

func TestLoadRefusesTamperedManifest(t *testing.T) {
	folders := func(rels ...string) []Folder {
		var out []Folder
		for _, r := range rels {
			out = append(out, Folder{Path: r, Present: true})
		}
		return out
	}
	all := AppFolders(pkg)
	for _, tc := range []struct {
		name string
		edit func(m *Manifest)
		want string
	}{
		{"extra folder", func(m *Manifest) { m.Folders = append(m.Folders, Folder{Path: "data/data/other"}) }, "4 folders"},
		{"foreign folder", func(m *Manifest) { m.Folders[0].Path = "data/data/other" }, "unexpected or repeated folder"},
		{"repeated folder", func(m *Manifest) { m.Folders = folders(all[0], all[0], all[1]) }, "unexpected or repeated folder"},
		{"no folders", func(m *Manifest) { m.Folders = nil }, "0 folders"},
		{"app id", func(m *Manifest) { m.AppID = "com.other" }, "belongs to com.other"},
		{"name", func(m *Manifest) { m.Name = "other" }, `named "other"`},
		{"version 0", func(m *Manifest) { m.Version = 0 }, "version 0"},
		{"newer version", func(m *Manifest) { m.Version = 99 }, "newer maestro-runner"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst, store, files := saved(t, CopyTree)
			mf := filepath.Join(store.Path(pkg, "s"), "manifest.json")
			var m Manifest
			if err := json.Unmarshal([]byte(read(t, mf)), &m); err != nil {
				t.Fatal(err)
			}
			tc.edit(&m)
			b, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			write(t, mf, string(b))
			if _, err := store.Restore(inst, pkg, "s", apkA); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			assertUnchanged(t, inst, files)
		})
	}
}

func TestSaveKeepsOlderSnapshotWhenSwapFails(t *testing.T) {
	inst, store, _ := saved(t, CopyTree)
	rename = func(from, to string) error {
		if strings.Contains(filepath.Base(from), ".tmp-") {
			return errors.New("rename refused")
		}
		return os.Rename(from, to)
	}
	defer func() { rename = os.Rename }()
	if _, err := store.Save(inst, pkg, "s", apkA, ""); err == nil {
		t.Fatal("no error")
	}
	if got := read(t, filepath.Join(store.Path(pkg, "s"), "files", AppFolders(pkg)[0], "f")); got != "saved" {
		t.Fatalf("older snapshot = %q", got)
	}
	entries, err := os.ReadDir(filepath.Join(store.Root, pkg))
	if err != nil {
		t.Fatal(err)
	}
	if names := entryNames(entries); names != ".lock s" {
		t.Fatalf("entries = %q", names)
	}
}

func TestIdentifyAPKs(t *testing.T) {
	dir := t.TempDir()
	base, split := filepath.Join(dir, "base.apk"), filepath.Join(dir, "split_config.arm64_v8a.apk")
	write(t, base, "base")
	write(t, split, "split-1")
	files := []APKFile{{Host: split, Device: "/data/app/x/split_config.arm64_v8a.apk"}, {Host: base, Device: "/data/app/x/base.apk"}}
	a, err := IdentifyAPKs(files)
	if err != nil {
		t.Fatal(err)
	}
	if a.Path != "/data/app/x/base.apk" || a.Size != int64(len("base")+len("split-1")) {
		t.Fatalf("apk = %+v", a)
	}
	one, err := IdentifyAPK(base, "/data/app/x/base.apk")
	if err != nil {
		t.Fatal(err)
	}
	if one.SHA256 == a.SHA256 {
		t.Fatal("the split is not part of the identity")
	}
	write(t, split, "split-2")
	b, err := IdentifyAPKs(files)
	if err != nil {
		t.Fatal(err)
	}
	if SameBuild(a, b) == nil {
		t.Fatal("a changed split compares as the same build")
	}
	if _, err := IdentifyAPKs(nil); err == nil {
		t.Fatal("no files: no error")
	}
}

// killedSwap moves appID's first folder aside, as a restore killed between
// its two renames leaves it.
func killedSwap(t *testing.T, inst string) (dst, old string) {
	t.Helper()
	dst = filepath.Join(inst, AppFolders(pkg)[0])
	old = dst + ".old-99999999"
	if err := os.Rename(dst, old); err != nil {
		t.Fatal(err)
	}
	return dst, old
}

func TestRestoreRecoversKilledSwap(t *testing.T) {
	for _, tc := range []struct {
		name string
		apk  APK
		fail bool // the clone
		want string
	}{
		{name: "restore succeeds", apk: apkA},
		{name: "staging fails", apk: apkA, fail: true, want: "disk full"},
		{name: "refused snapshot", apk: APK{Size: 10, SHA256: "bbbb"}, want: "different APK build"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst, store, files := saved(t, CopyTree)
			killedSwap(t, inst)
			if tc.fail {
				store.Clone = func(string, string) error { return errors.New("disk full") }
			}
			_, err := store.Restore(inst, pkg, "s", tc.apk)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				if got := read(t, files[0]); got != "saved" {
					t.Fatalf("%s = %q", files[0], got)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			assertUnchanged(t, inst, files)
		})
	}
}

func TestRestoreKeepsLeftoversUntilStaged(t *testing.T) {
	inst, store, files := saved(t, CopyTree)
	old := filepath.Join(inst, AppFolders(pkg)[0]) + ".old-99999999"
	write(t, filepath.Join(old, "f"), "before the crash")
	store.Clone = func(string, string) error { return errors.New("disk full") }
	if _, err := store.Restore(inst, pkg, "s", apkA); err == nil {
		t.Fatal("no error")
	}
	if got := read(t, filepath.Join(old, "f")); got != "before the crash" {
		t.Fatalf("leftover = %q", got)
	}
	if got := read(t, files[0]); got != "current" {
		t.Fatalf("%s = %q", files[0], got)
	}
}

func TestSaveRecoversKilledSwap(t *testing.T) {
	inst, store, _ := saved(t, CopyTree)
	killedSwap(t, inst)
	if _, err := store.Save(inst, pkg, "s2", apkA, ""); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(store.Path(pkg, "s2"), "files", AppFolders(pkg)[0], "f")); got != "current" {
		t.Fatalf("snapshot = %q", got)
	}
}

func TestTidy(t *testing.T) {
	const dead = "99999999"
	live := strconv.Itoa(os.Getppid())
	for _, tc := range []struct {
		name    string
		dirs    []string // before; each holds a file with its own name
		want    string   // entries after
		content string   // of s's file after
	}{
		{"stages removed", []string{"s", ".s.tmp-123", ".other.tmp-4"}, "s", "s"},
		{"dead runner's old removed", []string{"s", ".s.old-" + dead}, "s", "s"},
		{"live runner's old kept", []string{"s", ".s.old-" + live}, ".s.old-" + live + " s", "s"},
		{"killed swap recovered", []string{".s.old-" + dead, ".s.tmp-7"}, "s", ".s.old-" + dead},
		{"name containing .old-", []string{".a.old-1.tmp-5", "s"}, "s", "s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			for _, d := range tc.dirs {
				write(t, filepath.Join(parent, d, "f"), d)
			}
			if err := tidy(parent); err != nil {
				t.Fatal(err)
			}
			entries, err := os.ReadDir(parent)
			if err != nil {
				t.Fatal(err)
			}
			if got := entryNames(entries); got != tc.want {
				t.Fatalf("entries = %q, want %q", got, tc.want)
			}
			if got := read(t, filepath.Join(parent, "s", "f")); got != tc.content {
				t.Fatalf("s = %q, want %q", got, tc.content)
			}
		})
	}
}

func TestRestoreRecoversKilledSnapshotSwap(t *testing.T) {
	inst, store, files := saved(t, CopyTree)
	final := store.Path(pkg, "s")
	if err := os.Rename(final, filepath.Join(store.Root, pkg, ".s.old-99999999")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Restore(inst, pkg, "s", apkA); err != nil {
		t.Fatal(err)
	}
	if got := read(t, files[0]); got != "saved" {
		t.Fatalf("%s = %q", files[0], got)
	}
}

func TestCopyTreeKeepsModesAndDirTimes(t *testing.T) {
	src := filepath.Join(t.TempDir(), "src")
	dir, file := filepath.Join(src, "d"), filepath.Join(src, "d", "f")
	write(t, file, "x")
	then := time.Unix(1000, 0)
	// Group and other write bits are what a umask would strip.
	for p, mode := range map[string]os.FileMode{file: 0o666, dir: 0o777, src: 0o775} {
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, then, then); err != nil {
			t.Fatal(err)
		}
	}
	dst := filepath.Join(t.TempDir(), "dst")
	if err := CopyTree(src, dst); err != nil {
		t.Fatal(err)
	}
	for rel, mode := range map[string]os.FileMode{"d/f": 0o666, "d": 0o777, ".": 0o775} {
		fi, err := os.Stat(filepath.Join(dst, rel))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != mode || !fi.ModTime().Equal(then) {
			t.Errorf("%s: mode %o mtime %v, want %o %v", rel, fi.Mode().Perm(), fi.ModTime(), mode, then)
		}
	}
}
