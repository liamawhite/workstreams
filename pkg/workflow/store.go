// Package workflow manages home repositories, workstreams, and features. It has
// no terminal or agent dependencies.
package workflow

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"github.com/google/uuid"
	"go.yaml.in/yaml/v4"
)

const SchemaVersion = 2

var keyPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
var repeatedDashes = regexp.MustCompile(`-{2,}`)

type Home struct {
	Repository string `yaml:"repository" json:"repository"`
	Path       string `yaml:"path" json:"path"`
}

type Type struct {
	SchemaVersion int    `yaml:"schema_version" json:"schema_version"`
	Key           string `yaml:"key" json:"key"`
	Name          string `yaml:"name" json:"name"`
	Home          Home   `yaml:"home" json:"home"`
}

// Record is task metadata. Keys and IDs are immutable; rename only changes Name.
type Record struct {
	SchemaVersion int       `yaml:"schema_version" json:"schema_version"`
	ID            string    `yaml:"id" json:"id"`
	Key           string    `yaml:"key" json:"key"`
	Name          string    `yaml:"name" json:"name"`
	Type          string    `yaml:"type" json:"type"`
	WorkstreamID  string    `yaml:"workstream_id,omitempty" json:"workstream_id,omitempty"`
	CreatedAt     time.Time `yaml:"created_at" json:"created_at"`
	Archived      bool      `yaml:"archived" json:"archived"`
}

type Selection struct {
	Type       Type    `json:"type"`
	Workstream *Record `json:"workstream,omitempty"`
	Feature    *Record `json:"feature,omitempty"`
}

func (s Selection) WorkstreamDir() string {
	if s.Workstream == nil {
		return ""
	}
	return filepath.Join(s.Type.Home.Path, "workstreams", s.Workstream.Key)
}

func (s Selection) FeatureDir() string {
	if s.Feature == nil {
		return ""
	}
	return filepath.Join(s.WorkstreamDir(), "features", s.Feature.Key)
}

// Environment includes empty values so selecting a workstream clears any stale
// feature context in a shell that previously selected a feature.
func (s Selection) Environment() map[string]string {
	env := map[string]string{
		"WORKSTREAM_HOME": s.Type.Home.Path, "WORKSTREAM_TYPE": s.Type.Key,
		"WORKSTREAM_ID": "", "WORKSTREAM_KEY": "", "WORKSTREAM_DIR": "",
		"WORKSTREAM_FEATURE_ID": "", "WORKSTREAM_FEATURE_KEY": "", "WORKSTREAM_FEATURE_DIR": "",
	}
	if s.Workstream != nil {
		env["WORKSTREAM_ID"], env["WORKSTREAM_KEY"], env["WORKSTREAM_DIR"] = s.Workstream.ID, s.Workstream.Key, s.WorkstreamDir()
	}
	if s.Feature != nil {
		env["WORKSTREAM_FEATURE_ID"], env["WORKSTREAM_FEATURE_KEY"], env["WORKSTREAM_FEATURE_DIR"] = s.Feature.ID, s.Feature.Key, s.FeatureDir()
	}
	return env
}

type Store struct{ ConfigDir string }

func NewStore(configDir string) (*Store, error) {
	if configDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		configDir = filepath.Join(home, ".workstreams")
	}
	dir, err := canonicalPath(configDir)
	if err != nil {
		return nil, err
	}
	return &Store{ConfigDir: dir}, nil
}

func Key(name string) (string, error) {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			b.WriteRune(r)
		case r == ' ':
			b.WriteRune('-')
		}
	}
	key := strings.Trim(repeatedDashes.ReplaceAllString(b.String(), "-"), "-")
	return key, validateKey(key)
}

func validateKey(key string) error {
	if !keyPattern.MatchString(key) {
		return fmt.Errorf("invalid key %q: use lowercase letters, digits, and single dashes, starting and ending with a letter or digit", key)
	}
	return nil
}

func validateName(name string) error {
	if strings.TrimSpace(name) == "" || strings.ContainsAny(name, "\x00\r\n") {
		return errors.New("name must be nonempty and contain no NUL or line breaks")
	}
	return nil
}

func canonicalPath(path string) (string, error) {
	if path == "" {
		return "", errors.New("path is required")
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if path == "~" {
			path = home
		} else {
			path = filepath.Join(home, strings.TrimPrefix(path, "~/"))
		}
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err == nil {
		return resolved, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	parent := filepath.Dir(path)
	if parent == path {
		return "", err
	}
	resolved, err = canonicalPath(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, filepath.Base(path)), nil
}

func decode(path string, value any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var header struct {
		SchemaVersion int `yaml:"schema_version"`
	}
	if err := yaml.Unmarshal(data, &header); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if header.SchemaVersion != SchemaVersion {
		return fmt.Errorf("%s has schema %d; v1 requires schema %d: migrate legacy configuration using the v1 migration guide; no legacy hooks will run", path, header.SchemaVersion, SchemaVersion)
	}
	d := yaml.NewDecoder(bytes.NewReader(data))
	d.KnownFields(true)
	if err := d.Decode(value); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("%s must contain exactly one YAML document", path)
	}
	return nil
}

// write writes metadata atomically so readers cannot observe a partial record.
func write(path string, value any) error {
	data, err := yaml.Marshal(value)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".metadata-*")
	if err != nil {
		return err
	}
	defer func() { _ = file.Close(); _ = os.Remove(file.Name()) }()
	if err := file.Chmod(0644); err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func (s *Store) locked(ctx context.Context, fn func() error) error {
	if err := os.MkdirAll(s.ConfigDir, 0755); err != nil {
		return err
	}
	lock := flock.New(filepath.Join(s.ConfigDir, ".catalog.lock"))
	defer func() { _ = lock.Close() }()
	ok, err := lock.TryLockContext(ctx, 25*time.Millisecond)
	if err != nil {
		return err
	}
	if !ok {
		return ctx.Err()
	}
	defer func() { _ = lock.Unlock() }()
	return fn()
}

func (s *Store) typePath(key string) (string, error) {
	if err := validateKey(key); err != nil {
		return "", err
	}
	return filepath.Join(s.ConfigDir, "types", key, "config.yaml"), nil
}

func (s *Store) Type(key string) (Type, error) {
	path, err := s.typePath(key)
	if err != nil {
		return Type{}, err
	}
	var t Type
	if err := decode(path, &t); err != nil {
		return t, err
	}
	if t.Key != key {
		return t, fmt.Errorf("type key does not match directory %q", key)
	}
	if err := validateName(t.Name); err != nil {
		return t, err
	}
	if strings.TrimSpace(t.Home.Repository) == "" || strings.HasPrefix(t.Home.Repository, "-") {
		return t, errors.New("home repository is required and must not start with a dash")
	}
	t.Home.Path, err = canonicalPath(t.Home.Path)
	return t, err
}

func (s *Store) Types() ([]Type, error) {
	entries, err := os.ReadDir(filepath.Join(s.ConfigDir, "types"))
	if errors.Is(err, os.ErrNotExist) {
		return []Type{}, nil
	}
	if err != nil {
		return nil, err
	}
	result := []Type{}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if !entry.IsDir() {
			continue
		}
		t, err := s.Type(entry.Name())
		if err != nil {
			return nil, err
		}
		for _, previous := range result {
			if previous.Home.Path == t.Home.Path {
				return nil, fmt.Errorf("types %q and %q share home %s", previous.Key, t.Key, t.Home.Path)
			}
		}
		result = append(result, t)
	}
	return result, nil
}

func (s *Store) AddType(ctx context.Context, name, repository, home string) (Type, error) {
	key, err := Key(name)
	if err != nil {
		return Type{}, err
	}
	if err := validateName(name); err != nil {
		return Type{}, err
	}
	if strings.TrimSpace(repository) == "" || strings.HasPrefix(repository, "-") {
		return Type{}, errors.New("--repository is required and must not start with a dash")
	}
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return Type{}, fmt.Errorf("resolving default type home: %w", err)
		}
		home = filepath.Join(userHome, "workstreams", key)
	}
	home, err = canonicalPath(home)
	if err != nil {
		return Type{}, err
	}
	t := Type{SchemaVersion: SchemaVersion, Key: key, Name: strings.TrimSpace(name), Home: Home{Repository: repository, Path: home}}
	err = s.locked(ctx, func() error {
		types, err := s.Types()
		if err != nil {
			return err
		}
		for _, existing := range types {
			if existing.Key == key {
				return fmt.Errorf("type %q already exists", key)
			}
			if existing.Home.Path == home {
				return fmt.Errorf("home %s already belongs to type %q", home, existing.Key)
			}
		}
		path, err := s.typePath(key)
		if err != nil {
			return err
		}
		if err := os.Mkdir(filepath.Dir(path), 0755); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(filepath.Dir(path)), 0755); err != nil {
				return err
			}
			if err := os.Mkdir(filepath.Dir(path), 0755); err != nil {
				return err
			}
		}
		if err := write(path, t); err != nil {
			_ = os.Remove(filepath.Dir(path))
			return err
		}
		return nil
	})
	return t, err
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w\n%s", args[0], err, strings.TrimSpace(string(output)))
	}
	return strings.TrimSpace(string(output)), nil
}

func validateHome(ctx context.Context, t Type) error {
	root, err := git(ctx, t.Home.Path, "rev-parse", "--show-toplevel")
	if err != nil {
		return fmt.Errorf("home %s is not ready; run workstreams home setup --type %s: %w", t.Home.Path, t.Key, err)
	}
	root, err = canonicalPath(root)
	if err != nil {
		return err
	}
	if root != t.Home.Path {
		return errors.New("configured home must be the Git repository root")
	}
	origin, err := git(ctx, t.Home.Path, "config", "--get", "remote.origin.url")
	if err != nil {
		return err
	}
	if origin != t.Home.Repository {
		return fmt.Errorf("home origin %q differs from configured repository %q; existing files and remotes were left unchanged", origin, t.Home.Repository)
	}
	return nil
}

// SetupHome validates an existing checkout or clones once into a staging directory.
// It never fetches or resets an existing home, and never runs legacy hooks.
func (s *Store) SetupHome(ctx context.Context, key string) (Type, error) {
	t, err := s.Type(key)
	if err != nil {
		return t, err
	}
	err = s.locked(ctx, func() error {
		if _, err := os.Lstat(t.Home.Path); err == nil {
			return validateHome(ctx, t)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(t.Home.Path), 0755); err != nil {
			return err
		}
		staging, err := os.MkdirTemp(filepath.Dir(t.Home.Path), ".workstreams-clone-*")
		if err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(staging) }()
		if _, err := git(ctx, "", "clone", "--", t.Home.Repository, staging); err != nil {
			return err
		}
		if _, err := os.Lstat(t.Home.Path); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("home destination appeared during clone: %s", t.Home.Path)
		}
		if err := os.Rename(staging, t.Home.Path); err != nil {
			return err
		}
		return validateHome(ctx, t)
	})
	return t, err
}

// taskPath rejects symlinks in task directories; a task must stay in its home.
func taskPath(home string, parts ...string) (string, error) {
	path := home
	for _, part := range parts {
		if err := validateKey(part); err != nil {
			return "", err
		}
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("task path must be a real directory: %s", path)
		}
	}
	return path, nil
}

func readRecord(path, key, typeKey, parentID string) (Record, error) {
	var r Record
	if info, err := os.Lstat(path); err != nil {
		return r, err
	} else if !info.Mode().IsRegular() {
		return r, fmt.Errorf("metadata must be a regular file: %s", path)
	}
	if err := decode(path, &r); err != nil {
		return r, err
	}
	if r.Key != key || r.Type != typeKey || r.WorkstreamID != parentID {
		return r, fmt.Errorf("metadata identity/parent mismatch in %s", path)
	}
	if _, err := uuid.Parse(r.ID); err != nil {
		return r, fmt.Errorf("invalid record ID in %s", path)
	}
	if r.CreatedAt.IsZero() {
		return r, fmt.Errorf("missing creation time in %s", path)
	}
	return r, validateName(r.Name)
}

func (s *Store) Select(typeKey, workstream, feature string) (Selection, error) {
	t, err := s.Type(typeKey)
	if err != nil {
		return Selection{}, err
	}
	selection := Selection{Type: t}
	if workstream == "" {
		if feature != "" {
			return selection, errors.New("feature requires a workstream")
		}
		return selection, nil
	}
	dir, err := taskPath(t.Home.Path, "workstreams", workstream)
	if err != nil {
		return selection, err
	}
	w, err := readRecord(filepath.Join(dir, ".workstream.yaml"), workstream, typeKey, "")
	if err != nil {
		return selection, err
	}
	selection.Workstream = &w
	if feature != "" {
		dir, err := taskPath(t.Home.Path, "workstreams", workstream, "features", feature)
		if err != nil {
			return selection, err
		}
		f, err := readRecord(filepath.Join(dir, ".feature.yaml"), feature, typeKey, w.ID)
		if err != nil {
			return selection, err
		}
		selection.Feature = &f
	}
	return selection, nil
}

func (s *Store) List(typeKey, workstream string, archived bool) ([]Selection, error) {
	parent, err := s.Select(typeKey, workstream, "")
	if err != nil {
		return nil, err
	}
	parts := []string{"workstreams"}
	metadata := ".workstream.yaml"
	if workstream != "" {
		parts = append(parts, workstream, "features")
		metadata = ".feature.yaml"
	}
	dir, err := taskPath(parent.Type.Home.Path, parts...)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return []Selection{}, nil
	}
	if err != nil {
		return nil, err
	}
	result := []Selection{}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if _, err := os.Lstat(filepath.Join(dir, entry.Name(), metadata)); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		var item Selection
		if workstream == "" {
			item, err = s.Select(typeKey, entry.Name(), "")
		} else {
			item, err = s.Select(typeKey, workstream, entry.Name())
		}
		if err != nil {
			return nil, err
		}
		r := item.Workstream
		if workstream != "" {
			r = item.Feature
		}
		if archived || !r.Archived {
			result = append(result, item)
		}
	}
	return result, nil
}

func (s *Store) Create(ctx context.Context, typeKey, workstream, name string) (Selection, error) {
	key, err := Key(name)
	if err != nil {
		return Selection{}, err
	}
	if err := validateName(name); err != nil {
		return Selection{}, err
	}
	var selection Selection
	err = s.locked(ctx, func() error {
		parent, err := s.Select(typeKey, workstream, "")
		if err != nil {
			return err
		}
		if err := validateHome(ctx, parent.Type); err != nil {
			return err
		}
		parts := []string{"workstreams", key}
		metadata := ".workstream.yaml"
		parentID := ""
		if workstream != "" {
			if parent.Workstream.Archived {
				return errors.New("cannot create a feature in an archived workstream")
			}
			parts = []string{"workstreams", workstream, "features", key}
			metadata = ".feature.yaml"
			parentID = parent.Workstream.ID
		}
		dir, err := taskPath(parent.Type.Home.Path, parts...)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(dir), 0755); err != nil {
			return err
		}
		if err := os.Mkdir(dir, 0755); err != nil {
			return fmt.Errorf("create %q: %w", key, err)
		}
		r := Record{SchemaVersion: SchemaVersion, ID: uuid.NewString(), Key: key, Name: strings.TrimSpace(name), Type: typeKey, WorkstreamID: parentID, CreatedAt: time.Now().UTC()}
		if err := write(filepath.Join(dir, metadata), r); err != nil {
			_ = os.Remove(dir)
			return err
		}
		selection = parent
		if workstream == "" {
			selection.Workstream = &r
		} else {
			selection.Feature = &r
		}
		return nil
	})
	return selection, err
}

// Update changes display name or archival state without moving or deleting files.
func (s *Store) Update(ctx context.Context, typeKey, workstream, feature, name string, archived *bool) (Selection, error) {
	if name != "" {
		if err := validateName(name); err != nil {
			return Selection{}, err
		}
	}
	var selection Selection
	err := s.locked(ctx, func() error {
		var err error
		selection, err = s.Select(typeKey, workstream, feature)
		if err != nil {
			return err
		}
		if selection.Workstream == nil {
			return errors.New("workstream is required")
		}
		r := selection.Workstream
		path := filepath.Join(selection.WorkstreamDir(), ".workstream.yaml")
		if selection.Feature != nil {
			r = selection.Feature
			path = filepath.Join(selection.FeatureDir(), ".feature.yaml")
		}
		if name != "" {
			r.Name = strings.TrimSpace(name)
		}
		if archived != nil {
			if *archived && selection.Feature != nil {
				if err := cleanupFeature(ctx, selection); err != nil {
					return err
				}
			}
			r.Archived = *archived
		}
		if err := write(path, r); err != nil {
			return err
		}
		if archived != nil && *archived && selection.Feature != nil {
			if err := os.Remove(filepath.Join(selection.FeatureDir(), ".archive-cleanup.yaml")); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("feature archived, but cleanup journal could not be removed: %w", err)
			}
		}
		return nil
	})
	return selection, err
}

// ByID resolves a multiplexer identity without deriving a task from labels/cwd.
func (s *Store) ByID(typeKey, workstreamID, featureID string) (Selection, error) {
	items, err := s.List(typeKey, "", true)
	if err != nil {
		return Selection{}, err
	}
	for _, item := range items {
		if item.Workstream.ID != workstreamID {
			continue
		}
		if featureID == "" {
			return item, nil
		}
		features, err := s.List(typeKey, item.Workstream.Key, true)
		if err != nil {
			return Selection{}, err
		}
		for _, f := range features {
			if f.Feature.ID == featureID {
				return f, nil
			}
		}
		return Selection{}, errors.New("feature identity not found in workstream")
	}
	return Selection{}, errors.New("workstream identity not found")
}
