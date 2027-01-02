package workflow

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = dir
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func fixture(t *testing.T) (*Store, string) {
	t.Helper()
	root := t.TempDir()
	upstream := filepath.Join(root, "upstream")
	runGit(t, "", "init", "--quiet", "--initial-branch=main", upstream)
	if err := os.WriteFile(filepath.Join(upstream, ".gitignore"), []byte("/.repos/\n/workstreams/\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(t, upstream, "add", ".gitignore")
	runGit(t, upstream, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "Initial")
	store, err := NewStore(filepath.Join(root, "config"))
	if err != nil {
		t.Fatal(err)
	}
	return store, upstream
}

func addType(t *testing.T, store *Store, upstream, name string) Type {
	t.Helper()
	typeConfig, err := store.AddType(context.Background(), name, upstream, filepath.Join(filepath.Dir(store.ConfigDir), name+"-home"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetupHome(context.Background(), typeConfig.Key); err != nil {
		t.Fatal(err)
	}
	return typeConfig
}

func create(t *testing.T, store *Store, typeKey, workstream, name string) Selection {
	t.Helper()
	selection, err := store.Create(context.Background(), typeKey, workstream, name)
	if err != nil {
		t.Fatal(err)
	}
	return selection
}

func TestKeysAllowLeadingDigits(t *testing.T) {
	for _, key := range []string{"2030-release", "2030", "1", "release-2030", "service"} {
		if err := validateKey(key); err != nil {
			t.Errorf("rejected valid key %q: %v", key, err)
		}
	}
	for _, key := range []string{"", "-2030", "2030-", "2030--release", "2030/milestones", "../2030", "2030_RELEASE", "2030 release"} {
		if err := validateKey(key); err == nil {
			t.Errorf("accepted invalid key %q", key)
		}
	}
	key, err := Key("2030 Release")
	if err != nil || key != "2030-release" {
		t.Fatalf("normalized key = %q, error = %v", key, err)
	}
}

func TestNumericKeysPersistAndReload(t *testing.T) {
	store, upstream := fixture(t)
	addType(t, store, upstream, "2030")
	w := create(t, store, "2030", "", "2030 Release")
	f := create(t, store, "2030", w.Workstream.Key, "2 Milestones")
	if w.Workstream.Key != "2030-release" || f.Feature.Key != "2-milestones" {
		t.Fatal("numeric task names produced unexpected keys")
	}
	reopened, err := NewStore(store.ConfigDir)
	if err != nil {
		t.Fatal(err)
	}
	workstreams, err := reopened.List("2030", "", false)
	if err != nil || len(workstreams) != 1 || workstreams[0].Workstream.ID != w.Workstream.ID {
		t.Fatalf("reloaded workstreams = %+v, error = %v", workstreams, err)
	}
	features, err := reopened.List("2030", w.Workstream.Key, false)
	if err != nil || len(features) != 1 || features[0].Feature.ID != f.Feature.ID {
		t.Fatalf("reloaded features = %+v, error = %v", features, err)
	}
}

func TestDefaultTypeHomesAndExplicitOverride(t *testing.T) {
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	store, upstream := fixture(t)
	ctx := context.Background()
	for _, name := range []string{"Go Service", "Istio"} {
		typeConfig, err := store.AddType(ctx, name, upstream, "")
		if err != nil {
			t.Fatal(err)
		}
		expectedHome, err := canonicalPath(filepath.Join(userHome, "workstreams", typeConfig.Key))
		if err != nil || typeConfig.Home.Path != expectedHome {
			t.Fatalf("default home: got %q, want %q; %v", typeConfig.Home.Path, expectedHome, err)
		}
		if _, err := os.Stat(expectedHome); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("registration unexpectedly created the checkout: %v", err)
		}
		stored, err := store.Type(typeConfig.Key)
		if err != nil || stored.Home.Path != expectedHome {
			t.Fatalf("default home was not persisted: %v", err)
		}
	}
	explicitHome := filepath.Join(t.TempDir(), "custom-home")
	typeConfig, err := store.AddType(ctx, "Personal", upstream, explicitHome)
	if err != nil {
		t.Fatal(err)
	}
	expectedHome, err := canonicalPath(explicitHome)
	if err != nil || typeConfig.Home.Path != expectedHome {
		t.Fatalf("explicit override: got %q, want %q; %v", typeConfig.Home.Path, expectedHome, err)
	}
	// A persisted default becomes an ordinary configured path, not a value that
	// changes when another process runs with a different home directory.
	original, err := store.Type("istio")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	stored, err := store.Type("istio")
	if err != nil || stored.Home.Path != original.Home.Path {
		t.Fatalf("existing home was reinterpreted: %v", err)
	}
}

func TestDefaultHomeSetupPreservesOccupiedDirectory(t *testing.T) {
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	store, upstream := fixture(t)
	typeConfig, err := store.AddType(context.Background(), "Istio", upstream, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(typeConfig.Home.Path, 0755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(typeConfig.Home.Path, "legacy-work.txt")
	if err := os.WriteFile(marker, []byte("unfinished work"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetupHome(context.Background(), "istio"); err == nil {
		t.Fatal("accepted an occupied default directory without a Git repository")
	}
	if content, err := os.ReadFile(marker); err != nil || string(content) != "unfinished work" {
		t.Fatalf("setup changed existing files: %v", err)
	}
}

func TestIndependentTypesAndStableFeatureIdentity(t *testing.T) {
	store, upstream := fixture(t)
	ctx := context.Background()
	for _, name := range []string{"istio", "personal"} {
		typeConfig := addType(t, store, upstream, name)
		workstream := create(t, store, name, "", "Gateway improvements")
		feature := create(t, store, name, workstream.Workstream.Key, "Connection draining")
		if feature.Type.Home.Path != typeConfig.Home.Path || feature.Feature.WorkstreamID != workstream.Workstream.ID {
			t.Fatal("incorrect home/parent identity")
		}
		originalID, originalDir := feature.Feature.ID, feature.FeatureDir()
		renamed, err := store.Update(ctx, name, workstream.Workstream.Key, feature.Feature.Key, "Draining", nil)
		if err != nil {
			t.Fatal(err)
		}
		if renamed.Feature.ID != originalID || renamed.FeatureDir() != originalDir || renamed.Feature.Name != "Draining" {
			t.Fatal("rename changed stable identity/path")
		}
		marker := filepath.Join(originalDir, "unfinished.txt")
		if err := os.WriteFile(marker, []byte("retain me"), 0644); err != nil {
			t.Fatal(err)
		}
		archived := true
		if _, err := store.Update(ctx, name, workstream.Workstream.Key, feature.Feature.Key, "", &archived); err != nil {
			t.Fatal(err)
		}
		active, err := store.List(name, workstream.Workstream.Key, false)
		if err != nil || len(active) != 0 {
			t.Fatalf("active list: %v %v", active, err)
		}
		all, err := store.List(name, workstream.Workstream.Key, true)
		if err != nil || len(all) != 1 {
			t.Fatalf("all list: %v %v", all, err)
		}
		if _, err := os.Stat(marker); err != nil {
			t.Fatal("archive removed feature files")
		}
		if output := runGit(t, typeConfig.Home.Path, "status", "--porcelain"); output != "" {
			t.Fatalf("task data leaked into home changes: %s", output)
		}
	}
	left, _ := store.Select("istio", "gateway-improvements", "connection-draining")
	right, _ := store.Select("personal", "gateway-improvements", "connection-draining")
	if left.Workstream.ID == right.Workstream.ID || left.Feature.ID == right.Feature.ID || left.FeatureDir() == right.FeatureDir() {
		t.Fatal("different types collided")
	}
}

func TestHomeSetupDoesNotResetExistingChanges(t *testing.T) {
	store, upstream := fixture(t)
	typeConfig := addType(t, store, upstream, "istio")
	marker := filepath.Join(typeConfig.Home.Path, "local.txt")
	if err := os.WriteFile(marker, []byte("unfinished"), 0644); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := store.SetupHome(context.Background(), "istio"); err != nil {
			t.Fatal(err)
		}
	}
	if content, err := os.ReadFile(marker); err != nil || string(content) != "unfinished" {
		t.Fatal("setup changed local work")
	}
	runGit(t, typeConfig.Home.Path, "remote", "set-url", "origin", "unexpected")
	if _, err := store.SetupHome(context.Background(), "istio"); err == nil {
		t.Fatal("accepted a mismatched origin")
	}
	if got := runGit(t, typeConfig.Home.Path, "config", "--get", "remote.origin.url"); got != "unexpected" {
		t.Fatal("setup changed the origin")
	}
}

func TestCloneFailureLeavesNoHomeOrStaging(t *testing.T) {
	store, _ := fixture(t)
	home := filepath.Join(filepath.Dir(store.ConfigDir), "missing-home")
	if _, err := store.AddType(context.Background(), "bad", filepath.Join(t.TempDir(), "nonexistent"), home); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetupHome(context.Background(), "bad"); err == nil {
		t.Fatal("clone unexpectedly succeeded")
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("home exists after failure: %v", err)
	}
	staging, err := filepath.Glob(filepath.Join(filepath.Dir(home), ".workstreams-clone-*"))
	if err != nil || len(staging) != 0 {
		t.Fatalf("staging leaked: %v %v", staging, err)
	}
}

func TestConcurrentCreationAndTaskPathValidation(t *testing.T) {
	store, upstream := fixture(t)
	typeConfig := addType(t, store, upstream, "istio")
	var group sync.WaitGroup
	results := make(chan error, 8)
	for range 8 {
		group.Go(func() { _, err := store.Create(context.Background(), "istio", "", "same-name"); results <- err })
	}
	group.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent creation succeeded %d times", successes)
	}
	if _, err := store.Select("istio", "../escape", ""); err == nil {
		t.Fatal("accepted path traversal")
	}
	dir := filepath.Join(typeConfig.Home.Path, "workstreams", "same-name")
	outside := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(dir, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Select("istio", "same-name", ""); err == nil {
		t.Fatal("followed a task directory symlink")
	}
}

func TestRejectsLegacyAndDuplicateCanonicalHomes(t *testing.T) {
	store, upstream := fixture(t)
	typeConfig := addType(t, store, upstream, "istio")
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(typeConfig.Home.Path, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddType(context.Background(), "duplicate", upstream, alias); err == nil {
		t.Fatal("accepted the same home through a symlink")
	}
	path, err := store.typePath("legacy")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("name: legacy\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Type("legacy"); err == nil || !strings.Contains(err.Error(), "migrate legacy") {
		t.Fatalf("missing migration error: %v", err)
	}
}

func TestRejectsCorruptParentAndUnknownMetadataFields(t *testing.T) {
	store, upstream := fixture(t)
	addType(t, store, upstream, "istio")
	w := create(t, store, "istio", "", "work")
	f := create(t, store, "istio", w.Workstream.Key, "feature")
	f.Feature.WorkstreamID = "different-parent"
	path := filepath.Join(f.FeatureDir(), ".feature.yaml")
	if err := write(path, f.Feature); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Select("istio", "work", "feature"); err == nil {
		t.Fatal("accepted corrupt parent identity")
	}
	f.Feature.WorkstreamID = w.Workstream.ID
	if err := write(path, f.Feature); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("unexpected: true\n"); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Select("istio", "work", "feature"); err == nil {
		t.Fatal("accepted unknown metadata fields")
	}
}
