// Command traindemo picks a scenario to show, with previews of its world and
// schedule, runs it with trainapp, drawing its progress, and replays it with
// trainviz; d and o open trainviz on the run's delay and occupancy pages.
// Quitting trainviz with q comes back to the picker; ctrl+c quits
// everything. e opens the selected scenario in trainedit, c starts a new one
// as a copy of it, and n a new one on a world picked in trainedit; the picker
// reads the scenarios again when trainedit quits.
//
//	traindemo [-dir scenarios] [-rule thresholds] [-bin dist]
//
// It runs trainapp, trainviz and trainedit as they are, so build them first
// (make build-traindemo builds them all into dist/). Runs are written to
// logs/demo/: the recording, for trainviz replay, and the KPIs.
//
// Without -dir and with no scenarios/ in the working directory, it uses the
// scenarios built into it: all of scenarios/ and profiles/, written to the
// user cache. Each start adds the ones missing there and refreshes the ones
// left unedited, so trainedit's edits stay.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"trainapp"
	"trainapp/visualization/runs"

	tea "charm.land/bubbletea/v2"
)

const buildHint = "build it with make build-traindemo, or give -bin"

func main() {
	log.SetFlags(0)
	dir := flag.String("dir", "scenarios", "directory of scenario files (JSON)")
	rule := flag.String("rule", "", "precedence rule to start with: thresholds, weighted or off; empty for the profile's")
	binDir := flag.String("bin", "", "directory with trainapp, trainviz and trainedit; empty to look next to traindemo, then in dist/, then on $PATH")
	outDir := flag.String("out", filepath.Join("logs", "demo"), "directory for the runs' recordings and KPIs")
	against := flag.String("against", "", "a bench file (trainbench -out) to show the runs' changes against; empty for the baseline b saved in -out, if any")
	flag.Parse()

	if !dirSet() {
		if _, err := os.Stat(*dir); errors.Is(err, fs.ErrNotExist) {
			d, err := unpackDemo()
			if err != nil {
				log.Fatal(err)
			}
			*dir = filepath.Join(d, "scenarios")
		}
	}

	ruleIdx := slices.Index(runs.Rules, *rule)
	if ruleIdx < 0 {
		log.Fatalf("unknown rule %q, want thresholds, weighted or off", *rule)
	}
	trainapp, err := runs.FindBin("trainapp", *binDir, buildHint)
	if err != nil {
		log.Fatal(err)
	}
	trainviz, err := runs.FindBin("trainviz", *binDir, buildHint)
	if err != nil {
		log.Fatal(err)
	}
	// trainedit is only needed to edit; without it e and n say how to get it
	trainedit, editErr := runs.FindBin("trainedit", *binDir, buildHint)

	p, err := newPicker(*dir, ruleIdx, bins{trainapp: trainapp, trainviz: trainviz, trainedit: trainedit, editErr: editErr}, *outDir)
	if err != nil {
		log.Fatal(err)
	}
	if err := p.loadBaseline(*against); err != nil {
		log.Fatal(err)
	}
	if _, err := tea.NewProgram(p).Run(); errors.Is(err, tea.ErrInterrupted) {
		os.Exit(runs.ExitInterrupted)
	} else if err != nil {
		log.Fatal(err)
	}
	if p.choice == choiceInterrupt {
		os.Exit(runs.ExitInterrupted)
	}
}

// bins are the commands the picker runs.
type bins struct {
	trainapp, trainviz, trainedit string
	editErr                       error // why there is no trainedit
}

// dirSet is whether -dir was given.
func dirSet() bool {
	set := false
	flag.Visit(func(f *flag.Flag) { set = set || f.Name == "dir" })
	return set
}

// unpackDemo brings the embedded scenarios and profiles into the user cache.
func unpackDemo() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	d := filepath.Join(cache, "trainapp", "demo")
	return d, syncDemo(d, trainapp.Demo)
}

// unpackedName is the file in the cache that records what syncDemo wrote.
const unpackedName = ".unpacked.json"

// syncDemo writes every file of src into dir that is missing there, or that
// is still as syncDemo last wrote it, so a newer build's scenarios reach a
// cache an older one filled. A file trainedit changed is kept, and so is one
// in the cache that src does not have, such as a new scenario. A cache from
// before the record only gets the missing files.
func syncDemo(dir string, src fs.FS) error {
	record := filepath.Join(dir, unpackedName)
	written := map[string]string{} // slash path → sha256 of what was written
	if b, err := os.ReadFile(record); err == nil {
		if err := json.Unmarshal(b, &written); err != nil {
			return fmt.Errorf("%s: %w", record, err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	err := fs.WalkDir(src, ".", func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		want, err := fs.ReadFile(src, p)
		if err != nil {
			return err
		}
		dst := filepath.Join(dir, filepath.FromSlash(p))
		have, err := os.ReadFile(dst)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return err
		case hash(have) != written[p]:
			return nil // edited, or from before the record: keep it
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, want, 0o644); err != nil {
			return err
		}
		written[p] = hash(want)
		return nil
	})
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(written, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(record, b, 0o644)
}

func hash(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
