// Package appstate is the EXPERIMENTAL app-state snapshot store behind the
// fork-only saveAppState / restoreAppState flow commands (droidsim only).
//
// droidsim keeps an app's data as plain host folders under the instance
// directory (~/.apksim/run/<instance>/), so a snapshot is a copy of those
// folders: a copy-on-write clone on APFS (instant), a plain recursive copy
// elsewhere. The feature is removable: see docs/experimental-app-state.md.
package appstate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// EnvDir overrides the snapshot root, like --app-state-dir.
const EnvDir = "MAESTRO_APP_STATE_DIR"

// Dir is the snapshot root set by --app-state-dir. Empty means EnvDir, then
// ~/.cache/maestro-runner/app-state.
var Dir string

// ErrUnsupported is the error both commands give on a driver that cannot
// snapshot app state (anything but droidsim).
var ErrUnsupported = errors.New("saveAppState/restoreAppState are experimental and droidsim-only")

// ErrNotFound means no snapshot of that name exists for the app.
var ErrNotFound = errors.New("app state not found")

// Driver is the optional capability a driver implements to run the
// commands. The executor finds it by type assertion.
type Driver interface {
	SaveAppState(appID, name string) (string, error)
	RestoreAppState(appID, name string) (string, error)
}

// Root returns the snapshot root directory.
func Root() string {
	if Dir != "" {
		return Dir
	}
	if v := strings.TrimSpace(os.Getenv(EnvDir)); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.Getenv("HOME")
	}
	return filepath.Join(home, ".cache", "maestro-runner", "app-state")
}

// manifestVersion is the manifest format; a newer one is refused.
const manifestVersion = 1

// APK identifies the installed build of an app.
type APK struct {
	Path    string `json:"path"` // device path from `pm path`
	Size    int64  `json:"size"`
	ModTime string `json:"modTime"`
	SHA256  string `json:"sha256"`
}

// Folder is one app data folder, relative to the instance directory.
type Folder struct {
	Path    string `json:"path"`
	Present bool   `json:"present"`
}

// Manifest describes a snapshot.
type Manifest struct {
	Version         int       `json:"version"`
	AppID           string    `json:"appId"`
	Name            string    `json:"name"`
	Created         time.Time `json:"created"`
	APK             APK       `json:"apk"`
	DroidsimVersion string    `json:"droidsimVersion,omitempty"`
	Folders         []Folder  `json:"folders"`
}

// AppFolders are the folders holding appID's data, relative to the instance
// directory.
func AppFolders(appID string) []string {
	return []string{
		filepath.Join("data", "data", appID),
		filepath.Join("data", "user_de", "0", appID),
		filepath.Join("sdcard", "Android", "data", appID),
	}
}

var reName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// CheckName rejects names that are not a single safe path element.
func CheckName(what, v string) error {
	if !reName.MatchString(v) || strings.Contains(v, "..") {
		return fmt.Errorf("invalid %s %q (use letters, digits, '.', '_' and '-')", what, v)
	}
	return nil
}

// Store saves and restores snapshots under Root.
type Store struct {
	Root string
	// Clone copies the directory tree src to dst, which must not exist.
	Clone func(src, dst string) error
	// Now is the clock for Created.
	Now func() time.Time
}

// NewStore returns a store at Root() that clones copy-on-write when it can.
func NewStore() *Store {
	return &Store{Root: Root(), Clone: CloneTree, Now: time.Now}
}

// Path returns the snapshot directory of appID's name.
func (s *Store) Path(appID, name string) string {
	return filepath.Join(s.Root, appID, name)
}

// Save snapshots appID's folders under instanceDir as name, replacing an
// older snapshot of that name. It first recovers what a killed save or
// restore moved aside. The app must not be running.
func (s *Store) Save(instanceDir, appID, name string, apk APK, droidsimVersion string) (*Manifest, error) {
	if err := checkNames(appID, name); err != nil {
		return nil, err
	}
	parent := filepath.Join(s.Root, appID)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, err
	}
	unlock, err := lockDir(parent)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := tidy(parent); err != nil {
		return nil, err
	}
	if err := recoverFolders(instanceDir, appID); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(parent, "."+name+".tmp-")
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(tmp)
		}
	}()

	m := &Manifest{
		Version:         manifestVersion,
		AppID:           appID,
		Name:            name,
		Created:         s.now().UTC(),
		APK:             apk,
		DroidsimVersion: droidsimVersion,
	}
	for _, rel := range AppFolders(appID) {
		src := filepath.Join(instanceDir, rel)
		fi, err := os.Lstat(src)
		if errors.Is(err, os.ErrNotExist) {
			m.Folders = append(m.Folders, Folder{Path: filepath.ToSlash(rel)})
			continue
		}
		if err != nil {
			return nil, err
		}
		if !fi.IsDir() {
			return nil, fmt.Errorf("app state: %s is not a directory", src)
		}
		dst := filepath.Join(tmp, "files", rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return nil, err
		}
		if err := s.Clone(src, dst); err != nil {
			return nil, fmt.Errorf("app state: copy %s: %w", src, err)
		}
		m.Folders = append(m.Folders, Folder{Path: filepath.ToSlash(rel), Present: true})
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(tmp, "manifest.json"), append(data, '\n'), 0o644); err != nil {
		return nil, err
	}
	// Move an older snapshot aside first, so a failed swap keeps it.
	final := s.Path(appID, name)
	old := filepath.Join(parent, "."+name+".old-"+strconv.Itoa(os.Getpid()))
	_ = os.RemoveAll(old)
	hadOld := false
	if _, err := os.Lstat(final); err == nil {
		if err := rename(final, old); err != nil {
			return nil, err
		}
		hadOld = true
	}
	if err := rename(tmp, final); err != nil {
		if hadOld {
			_ = rename(old, final)
		}
		return nil, err
	}
	keep = true
	if hadOld {
		_ = os.RemoveAll(old)
	}
	return m, nil
}

// Load reads and checks the manifest of appID's snapshot name.
func (s *Store) Load(appID, name string) (*Manifest, error) {
	if err := checkNames(appID, name); err != nil {
		return nil, err
	}
	dir := s.Path(appID, name)
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: no app state %q for %s in %s (run saveAppState: %s first)", ErrNotFound, name, appID, dir, name)
	}
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("app state %q: bad manifest %s: %w", name, dir, err)
	}
	if m.Version > manifestVersion {
		return nil, fmt.Errorf("app state %q was saved by a newer maestro-runner (manifest version %d)", name, m.Version)
	}
	if err := m.check(appID, name); err != nil {
		return nil, fmt.Errorf("app state %q: bad manifest %s: %w", name, dir, err)
	}
	return &m, nil
}

// check refuses a manifest that is not exactly what Save writes for appID's
// name: the folder list must be AppFolders(appID), each once.
func (m *Manifest) check(appID, name string) error {
	if m.Version <= 0 {
		return fmt.Errorf("version %d", m.Version)
	}
	if m.AppID != appID {
		return fmt.Errorf("it belongs to %s, not %s", m.AppID, appID)
	}
	if m.Name != name {
		return fmt.Errorf("it is named %q", m.Name)
	}
	want := map[string]bool{}
	for _, rel := range AppFolders(appID) {
		want[filepath.ToSlash(rel)] = true
	}
	if len(m.Folders) != len(want) {
		return fmt.Errorf("%d folders, want %d", len(m.Folders), len(want))
	}
	for _, f := range m.Folders {
		if !want[f.Path] {
			return fmt.Errorf("unexpected or repeated folder %s", f.Path)
		}
		delete(want, f.Path)
	}
	return nil
}

// rename is os.Rename; tests replace it to fail a swap.
var rename = os.Rename

// swap is one app folder of a restore.
type swap struct {
	dst, stage, old string
	present         bool // the snapshot has the folder (else it is removed)
	hadOld          bool // dst existed and was moved to old
}

// Restore replaces appID's folders under instanceDir with snapshot name. It
// is all or nothing: every folder is cloned next to its target first, then
// the targets are swapped, and a failure puts the old folders back. It fails,
// changing nothing, when the snapshot was taken from another build of the app
// than apk. The app must not be running.
//
// A killed restore can leave a folder moved aside (dst.old-<pid>); the next
// save or restore puts it back before doing anything else.
func (s *Store) Restore(instanceDir, appID, name string, apk APK) (*Manifest, error) {
	if err := checkNames(appID, name); err != nil {
		return nil, err
	}
	parent := filepath.Join(s.Root, appID)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return nil, err
	}
	unlock, err := lockDir(parent)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := tidy(parent); err != nil {
		return nil, err
	}
	if err := recoverFolders(instanceDir, appID); err != nil {
		return nil, err
	}
	m, err := s.Load(appID, name)
	if err != nil {
		return nil, err
	}
	if err := SameBuild(m.APK, apk); err != nil {
		return nil, fmt.Errorf("app state %q of %s: %w; save it again with this build", name, appID, err)
	}

	dir := s.Path(appID, name)
	pid := strconv.Itoa(os.Getpid())
	var swaps []*swap
	cleanup := func() {
		for _, w := range swaps {
			if w.stage != "" {
				_ = os.RemoveAll(w.stage)
			}
		}
	}
	// 1. Stage every present folder next to its target.
	for _, f := range m.Folders {
		rel := filepath.FromSlash(f.Path)
		dst := filepath.Join(instanceDir, rel)
		w := &swap{dst: dst, old: dst + ".old-" + pid, present: f.Present}
		swaps = append(swaps, w)
		if !f.Present {
			continue
		}
		src := filepath.Join(dir, "files", rel)
		fi, err := os.Lstat(src)
		if err != nil {
			cleanup()
			return nil, fmt.Errorf("app state %q: %w", name, err)
		}
		if !fi.IsDir() {
			cleanup()
			return nil, fmt.Errorf("app state %q: %s is not a directory", name, src)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			cleanup()
			return nil, err
		}
		w.stage = dst + ".restore-" + pid
		_ = os.RemoveAll(w.stage) // a killed run with this pid
		if err := s.Clone(src, w.stage); err != nil {
			cleanup()
			return nil, fmt.Errorf("app state: copy into %s: %w", dst, err)
		}
	}
	// Every stage is cloned, so what earlier killed runs left can go.
	for _, w := range swaps {
		removeLeftovers(w.dst, w.stage)
	}
	// 2. Swap: move each target aside, then the stage in.
	var done []*swap
	rollback := func() {
		for i := len(done) - 1; i >= 0; i-- {
			w := done[i]
			if w.present {
				_ = os.RemoveAll(w.dst)
			}
			if w.hadOld {
				_ = rename(w.old, w.dst)
			}
		}
		cleanup()
	}
	for _, w := range swaps {
		if _, err := os.Lstat(w.dst); err == nil {
			if err := rename(w.dst, w.old); err != nil {
				rollback()
				return nil, fmt.Errorf("app state: restore %s: %w", w.dst, err)
			}
			w.hadOld = true
		}
		if w.present {
			if err := rename(w.stage, w.dst); err != nil {
				if w.hadOld {
					_ = rename(w.old, w.dst)
				}
				rollback()
				return nil, fmt.Errorf("app state: restore %s: %w", w.dst, err)
			}
		}
		done = append(done, w)
	}
	// 3. Commit: drop the old copies. Each is renamed first, so a run killed
	// while deleting cannot leave half a folder for recoverFolders to put back.
	for _, w := range done {
		if !w.hadOld {
			continue
		}
		trash := w.dst + ".restore-done-" + pid
		if err := rename(w.old, trash); err != nil {
			trash = w.old
		}
		_ = os.RemoveAll(trash)
	}
	return m, nil
}

// recoverFolders puts back the app folders a killed restore moved aside:
// with a folder missing, its .old-* copy is the only data left.
func recoverFolders(instanceDir, appID string) error {
	for _, rel := range AppFolders(appID) {
		dst := filepath.Join(instanceDir, rel)
		if _, err := os.Lstat(dst); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		matches, err := filepath.Glob(globEscape(dst) + ".old-*")
		if err != nil {
			return err
		}
		var newest string
		var at time.Time
		for _, p := range matches {
			fi, err := os.Lstat(p)
			if err != nil {
				return err
			}
			if newest == "" || fi.ModTime().After(at) {
				newest, at = p, fi.ModTime()
			}
		}
		if newest == "" {
			continue
		}
		if err := rename(newest, dst); err != nil {
			return fmt.Errorf("app state: recover %s: %w", dst, err)
		}
	}
	return nil
}

// removeLeftovers removes the stage and old copies of dst that killed
// restores left behind, keeping the current stage. The droidsim instance is
// claimed by one runner at a time.
func removeLeftovers(dst, stage string) {
	for _, pat := range []string{".restore-*", ".old-*"} {
		matches, _ := filepath.Glob(globEscape(dst) + pat)
		for _, p := range matches {
			if p != stage {
				_ = os.RemoveAll(p)
			}
		}
	}
}

// reScratch matches Save's scratch directories: .<name>.tmp-<random> and
// .<name>.old-<pid>.
var reScratch = regexp.MustCompile(`^\.(.+)\.(tmp|old)-(\d+)$`)

// tidy clears up after killed saves in one app's snapshot directory. A
// snapshot moved aside and never replaced is put back; stages and the old
// copies of dead runners are removed. The caller holds the lock, so no save
// is in progress.
func tidy(parent string) error {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return err
	}
	for _, e := range entries {
		m := reScratch.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		p := filepath.Join(parent, e.Name())
		if m[2] == "old" {
			final := filepath.Join(parent, m[1])
			if _, err := os.Lstat(final); errors.Is(err, os.ErrNotExist) {
				if err := rename(p, final); err != nil {
					return fmt.Errorf("app state: recover %s: %w", final, err)
				}
				continue
			}
			if pid, err := strconv.Atoi(m[3]); err != nil || (pid != os.Getpid() && pidAlive(pid)) {
				continue
			}
		}
		_ = os.RemoveAll(p)
	}
	return nil
}

func globEscape(p string) string {
	r := strings.NewReplacer(`*`, `\*`, `?`, `\?`, `[`, `\[`)
	return r.Replace(p)
}

func checkNames(appID, name string) error {
	if err := CheckName("appId", appID); err != nil {
		return err
	}
	return CheckName("app state name", name)
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// SameBuild reports, as an error, whether saved and installed differ. The
// SHA-256 of the installed APK files (base and splits) decides: a reinstall
// of the same build passes.
func SameBuild(saved, installed APK) error {
	if saved.SHA256 == "" || installed.SHA256 == "" {
		return fmt.Errorf("the APK identity is unknown")
	}
	if saved.SHA256 != installed.SHA256 || saved.Size != installed.Size {
		return fmt.Errorf("saved from a different APK build (sha256 %s, %d bytes) than the installed one (sha256 %s, %d bytes)",
			short(saved.SHA256), saved.Size, short(installed.SHA256), installed.Size)
	}
	return nil
}

func short(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

// apkHashes caches hashes by path, size and mtime: hashing a large APK on
// every save and restore would cost more than the copy.
var (
	apkHashesMu sync.Mutex
	apkHashes   = map[string]string{}
)

// APKFile is one installed APK file (base or split) of an app.
type APKFile struct {
	Host   string // path on the host
	Device string // path on the device, from `pm path`
}

// IdentifyAPK returns the identity of the APK at hostPath, whose device path
// is devicePath.
func IdentifyAPK(hostPath, devicePath string) (APK, error) {
	return IdentifyAPKs([]APKFile{{Host: hostPath, Device: devicePath}})
}

// IdentifyAPKs returns the identity of an app installed as files (base.apk
// and any splits). One file's SHA256 is its hash; several files hash their
// sorted "name sha256" lines, so a changed split is a different build. Path
// is the base.apk device path (else the first file's), Size the total.
func IdentifyAPKs(files []APKFile) (APK, error) {
	if len(files) == 0 {
		return APK{}, fmt.Errorf("app state: no installed APK")
	}
	var out APK
	var lines []string
	var newest time.Time
	for _, f := range files {
		sum, fi, err := hashFile(f.Host)
		if err != nil {
			return APK{}, err
		}
		out.Size += fi.Size()
		if fi.ModTime().After(newest) {
			newest = fi.ModTime()
		}
		if out.Path == "" || strings.HasSuffix(f.Device, "/base.apk") {
			out.Path = f.Device
		}
		lines = append(lines, path.Base(f.Device)+" "+sum)
		out.SHA256 = sum
	}
	if len(files) > 1 {
		sort.Strings(lines)
		h := sha256.Sum256([]byte(strings.Join(lines, "\n")))
		out.SHA256 = hex.EncodeToString(h[:])
	}
	out.ModTime = newest.UTC().Format(time.RFC3339Nano)
	return out, nil
}

func hashFile(hostPath string) (string, os.FileInfo, error) {
	fi, err := os.Stat(hostPath)
	if err != nil {
		return "", nil, fmt.Errorf("app state: installed APK: %w", err)
	}
	key := hostPath + "\x00" + strconv.FormatInt(fi.Size(), 10) + "\x00" + fi.ModTime().UTC().Format(time.RFC3339Nano)
	apkHashesMu.Lock()
	sum, ok := apkHashes[key]
	apkHashesMu.Unlock()
	if ok {
		return sum, fi, nil
	}
	f, err := os.Open(hostPath)
	if err != nil {
		return "", nil, fmt.Errorf("app state: installed APK: %w", err)
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	_ = f.Close()
	if err != nil {
		return "", nil, fmt.Errorf("app state: hash %s: %w", hostPath, err)
	}
	sum = hex.EncodeToString(h.Sum(nil))
	apkHashesMu.Lock()
	apkHashes[key] = sum
	apkHashesMu.Unlock()
	return sum, fi, nil
}
