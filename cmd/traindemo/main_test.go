package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"trainapp"
)

func read(t *testing.T, dir, p string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A newer build's scenarios reach the cache; trainedit's edits and the
// cache's own scenarios stay.
func TestSyncDemo(t *testing.T) {
	dir := t.TempDir()
	v1 := fstest.MapFS{
		"scenarios/a.json":           {Data: []byte("a1")},
		"scenarios/b.json":           {Data: []byte("b1")},
		"scenarios/schedules/a.json": {Data: []byte("sa1")},
	}
	if err := syncDemo(dir, v1); err != nil {
		t.Fatal(err)
	}
	if got := read(t, dir, "scenarios/schedules/a.json"); got != "sa1" {
		t.Fatalf("schedule = %q, want sa1", got)
	}

	// trainedit edits b and makes c
	os.WriteFile(filepath.Join(dir, "scenarios", "b.json"), []byte("edited"), 0o644)
	os.WriteFile(filepath.Join(dir, "scenarios", "c.json"), []byte("mine"), 0o644)

	v2 := fstest.MapFS{
		"scenarios/a.json":           {Data: []byte("a2")},
		"scenarios/b.json":           {Data: []byte("b2")},
		"scenarios/c.json":           {Data: []byte("c2")},
		"scenarios/d.json":           {Data: []byte("d2")},
		"scenarios/schedules/a.json": {Data: []byte("sa1")},
	}
	if err := syncDemo(dir, v2); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{
		"scenarios/a.json": "a2",     // unedited: refreshed
		"scenarios/b.json": "edited", // edited: kept
		"scenarios/c.json": "mine",   // the cache's own: kept
		"scenarios/d.json": "d2",     // new: added
	} {
		if got := read(t, dir, p); got != want {
			t.Errorf("%s = %q, want %q", p, got, want)
		}
	}
}

// A cache filled before the record only gets the files it is missing.
func TestSyncDemoOldCache(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "scenarios"), 0o755)
	os.WriteFile(filepath.Join(dir, "scenarios", "a.json"), []byte("old"), 0o644)
	src := fstest.MapFS{
		"scenarios/a.json": {Data: []byte("a2")},
		"scenarios/d.json": {Data: []byte("d2")},
	}
	if err := syncDemo(dir, src); err != nil {
		t.Fatal(err)
	}
	if got := read(t, dir, "scenarios/a.json"); got != "old" {
		t.Errorf("a = %q, want old", got)
	}
	if got := read(t, dir, "scenarios/d.json"); got != "d2" {
		t.Errorf("d = %q, want d2", got)
	}
}

// Every scenario in the repo is in the binary.
func TestDemoHasAllScenarios(t *testing.T) {
	err := filepath.WalkDir(filepath.Join("..", "..", "scenarios"), func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || e.Name()[0] == '.' {
			return err
		}
		rel, _ := filepath.Rel(filepath.Join("..", ".."), p)
		if _, err := fs.Stat(trainapp.Demo, filepath.ToSlash(rel)); err != nil {
			t.Errorf("%s is not embedded: %v", rel, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
