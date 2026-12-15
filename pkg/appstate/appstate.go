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
	"path/filepath"
	"regexp"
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
// older snapshot of that name. The app must not be running.
func (s *Store) Save(instanceDir, appID, name string, apk APK, droidsimVersion string) (*Manifest, error) {
	if err := CheckName("appId", appID); err != nil {
		return nil, err
	}
	if err := CheckName("app state name", name); err != nil {
		return nil, err
	}
	parent := filepath.Join(s.Root, appID)
	if err := os.MkdirAll(parent, 0o755); err != nil {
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
	final := s.Path(appID, name)
	if err := os.RemoveAll(final); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, final); err != nil {
		return nil, err
	}
	keep = true
	return m, nil
}

// Load reads the manifest of appID's snapshot name.
func (s *Store) Load(appID, name string) (*Manifest, error) {
	if err := CheckName("appId", appID); err != nil {
		return nil, err
	}
	if err := CheckName("app state name", name); err != nil {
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
	return &m, nil
}

// Restore replaces appID's folders under instanceDir with snapshot name. It
// fails, changing nothing, when the snapshot was taken from another build of
// the app than apk. The app must not be running.
func (s *Store) Restore(instanceDir, appID, name string, apk APK) (*Manifest, error) {
	m, err := s.Load(appID, name)
	if err != nil {
		return nil, err
	}
	if m.AppID != appID {
		return nil, fmt.Errorf("app state %q belongs to %s, not %s", name, m.AppID, appID)
	}
	if err := SameBuild(m.APK, apk); err != nil {
		return nil, fmt.Errorf("app state %q of %s: %w; save it again with this build", name, appID, err)
	}
	dir := s.Path(appID, name)
	for _, f := range m.Folders {
		rel := filepath.FromSlash(f.Path)
		if !isAppFolder(appID, rel) {
			return nil, fmt.Errorf("app state %q: unexpected folder %s in manifest", name, f.Path)
		}
		dst := filepath.Join(instanceDir, rel)
		if !f.Present {
			if err := os.RemoveAll(dst); err != nil {
				return nil, err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return nil, err
		}
		// Clone next to dst first, so a failed copy leaves dst as it was.
		stage := dst + ".restore-" + strconv.Itoa(os.Getpid())
		_ = os.RemoveAll(stage)
		if err := s.Clone(filepath.Join(dir, "files", rel), stage); err != nil {
			_ = os.RemoveAll(stage)
			return nil, fmt.Errorf("app state: copy into %s: %w", dst, err)
		}
		if err := os.RemoveAll(dst); err != nil {
			_ = os.RemoveAll(stage)
			return nil, err
		}
		if err := os.Rename(stage, dst); err != nil {
			return nil, err
		}
	}
	return m, nil
}

func isAppFolder(appID, rel string) bool {
	for _, f := range AppFolders(appID) {
		if f == rel {
			return true
		}
	}
	return false
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// SameBuild reports, as an error, whether saved and installed differ. The
// SHA-256 of base.apk decides: a reinstall of the same build passes.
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

// IdentifyAPK returns the identity of the APK at hostPath, whose device path
// is devicePath.
func IdentifyAPK(hostPath, devicePath string) (APK, error) {
	fi, err := os.Stat(hostPath)
	if err != nil {
		return APK{}, fmt.Errorf("app state: installed APK: %w", err)
	}
	mod := fi.ModTime().UTC().Format(time.RFC3339Nano)
	key := hostPath + "\x00" + strconv.FormatInt(fi.Size(), 10) + "\x00" + mod
	apkHashesMu.Lock()
	sum, ok := apkHashes[key]
	apkHashesMu.Unlock()
	if !ok {
		f, err := os.Open(hostPath)
		if err != nil {
			return APK{}, fmt.Errorf("app state: installed APK: %w", err)
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		_ = f.Close()
		if err != nil {
			return APK{}, fmt.Errorf("app state: hash %s: %w", hostPath, err)
		}
		sum = hex.EncodeToString(h.Sum(nil))
		apkHashesMu.Lock()
		apkHashes[key] = sum
		apkHashesMu.Unlock()
	}
	return APK{Path: devicePath, Size: fi.Size(), ModTime: mod, SHA256: sum}, nil
}
