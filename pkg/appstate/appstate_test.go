package appstate

import (
	"errors"
	"os"
	"path/filepath"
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
	if len(entries) != 1 {
		t.Fatalf("temp dirs left: %v", entries)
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
