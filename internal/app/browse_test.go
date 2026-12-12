package app

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/paul-nameless/qit/internal/ui"
)

func keyEditor(t *testing.T, keys ...ui.Key) *ui.Editor {
	f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	term := &ui.Terminal{Keys: make(chan ui.Key, len(keys)+1)}
	for _, k := range keys {
		term.Keys <- k
	}
	term.Keys <- ui.Key{Kind: ui.KeyEOF}
	return ui.NewEditor(term, ui.NewPrinter(f), "")
}

func runes(s string) []ui.Key {
	var keys []ui.Key
	for _, r := range s {
		keys = append(keys, ui.Key{Kind: ui.KeyRune, Rune: r})
	}
	return keys
}

func browseTree(t *testing.T) string {
	dir := t.TempDir()
	for _, p := range []string{"b dir/inner.go", "a.txt", ".hidden", "sub/x.go"} {
		path := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "sub"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestReadDirListsEverythingFoldersFirst(t *testing.T) {
	var names []string
	fs := browseFS{os.ReadDir, os.Stat}
	for _, it := range fs.list(context.Background(), browseTree(t)).Items {
		names = append(names, it.Name)
	}
	if got := strings.Join(names, ","); got != "b dir/,link/,sub/,.hidden,a.txt" {
		t.Errorf("got %s", got)
	}
}

func TestBrowseFilesPathQuery(t *testing.T) {
	dir := browseTree(t)
	tab := ui.Key{Kind: ui.KeyTab}
	// typing a folder path navigates into it; Tab then picks the first entry
	got, ok := browseFiles(keyEditor(t, append(runes("sub/"), tab)...), dir)
	if !ok || got != "sub/x.go" {
		t.Errorf("typed folder path: got %q %v, want sub/x.go", got, ok)
	}
}

func TestBrowseFilesPathQueryDotSegments(t *testing.T) {
	dir := browseTree(t)
	tab := ui.Key{Kind: ui.KeyTab}
	got, ok := browseFiles(keyEditor(t, append(runes("./sub/./"), tab)...), dir)
	if !ok || got != "sub/x.go" {
		t.Errorf("dot segments: got %q %v, want sub/x.go", got, ok)
	}
}

func TestBrowseResolve(t *testing.T) {
	dir := browseTree(t)
	// resolve is a closure inside browseFiles; test it indirectly via browseFiles
	// but also verify the path resolution logic directly
	fs := browseFS{os.ReadDir, os.Stat}
	sub := filepath.Join(dir, "sub")
	if !fs.isDir(sub) {
		t.Fatal("sub should be a dir")
	}
	if fs.isDir(filepath.Join(dir, "nope")) {
		t.Error("nope should not be a dir")
	}
	if fs.isDir(filepath.Join(dir, "a.txt")) {
		t.Error("a.txt is not a dir")
	}
	// filepath.Join cleans dot segments
	if got := filepath.Join(dir, "./sub/."); got != sub {
		t.Errorf("Join cleaning: %q != %q", got, sub)
	}
}

func TestBrowseFilesPathQueryNoPick(t *testing.T) {
	dir := browseTree(t)
	esc := ui.Key{Kind: ui.KeyEsc}
	// Esc cancels after a path filter was typed
	if _, ok := browseFiles(keyEditor(t, append(runes("sub/"), esc)...), dir); ok {
		t.Error("esc should cancel")
	}
	// a file path with trailing slash is not a directory; OnFilter returns nil, list stays
	if _, ok := browseFiles(keyEditor(t, append(runes("a.txt/"), esc)...), dir); ok {
		t.Error("esc after file path should cancel")
	}
	// a missing folder does not navigate; Esc cancels
	if _, ok := browseFiles(keyEditor(t, append(runes("nope/"), esc)...), dir); ok {
		t.Error("esc after missing folder should cancel")
	}
}

func TestBrowseFiles(t *testing.T) {
	dir := browseTree(t)
	enter := ui.Key{Kind: ui.KeyEnter}
	cases := []struct {
		start string
		keys  []ui.Key
		want  string
	}{
		{dir, append(runes("bdir"), enter, enter), "b dir/inner.go"},
		{dir, append(runes("sub"), ui.Key{Kind: ui.KeyTab}), "sub/"},
		{filepath.Join(dir, "sub"), append([]ui.Key{{Kind: ui.KeyLeft}}, append(runes("a.txt"), enter)...), filepath.Join(dir, "a.txt")},
	}
	for i, c := range cases {
		got, ok := browseFiles(keyEditor(t, c.keys...), c.start)
		if !ok || got != c.want {
			t.Errorf("%d: got %q %v, want %q", i, got, ok, c.want)
		}
	}
	if _, ok := browseFiles(keyEditor(t, ui.Key{Kind: ui.KeyEsc}), dir); ok {
		t.Error("esc should cancel")
	}
}

func TestBrowseCancelsBlockedIO(t *testing.T) {
	t.Parallel()
	dir := browseTree(t)
	for _, op := range []string{"read", "path check", "symlink check"} {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			ed := keyEditor(t)
			synctest.Test(t, func(t *testing.T) {
				ed.T.Keys = make(chan ui.Key, 8)
				ed.Interrupt = make(chan struct{}, 1)
				started, release := make(chan struct{}), make(chan struct{})
				defer close(release)
				block := func() { close(started); <-release }
				fs := browseFS{os.ReadDir, os.Stat}
				switch op {
				case "read":
					fs.readDir = func(p string) ([]os.DirEntry, error) { block(); return os.ReadDir(p) }
				case "path check":
					for _, k := range runes("sub/") {
						ed.T.Keys <- k
					}
					fs.stat = func(p string) (os.FileInfo, error) {
						if p == filepath.Join(dir, "sub") {
							block()
						}
						return os.Stat(p)
					}
				case "symlink check":
					fs.stat = func(p string) (os.FileInfo, error) { block(); return os.Stat(p) }
				}
				go func() {
					<-started
					if op == "symlink check" {
						ed.Interrupt <- struct{}{}
					} else {
						ed.T.Keys <- ui.Key{Kind: ui.KeyEsc}
					}
				}()
				start := time.Now()
				if path, ok := browseWith(ed, dir, nil, fs, browseDirTimeout, make(chan struct{}, 1)); ok || path != "" {
					t.Fatalf("canceled browse returned %q, %v", path, ok)
				}
				if time.Since(start) != 0 {
					t.Fatal("cancellation waited for the deadline")
				}
			})
		})
	}
}

func TestBrowseTimeoutKeepsCurrentDirectory(t *testing.T) {
	t.Parallel()
	dir := browseTree(t)
	ed := keyEditor(t)
	synctest.Test(t, func(t *testing.T) {
		ed.T.Keys = make(chan ui.Key, 16)
		ed.Interrupt = make(chan struct{}, 1)
		started, release := make(chan struct{}), make(chan struct{})
		fs := browseFS{os.ReadDir, func(p string) (os.FileInfo, error) {
			if p == filepath.Join(dir, "sub") {
				close(started)
				<-release
			}
			return os.Stat(p)
		}}
		for _, k := range runes("sub/") {
			ed.T.Keys <- k
		}
		go func() {
			<-started
			<-time.After(browseDirTimeout + time.Millisecond)
			close(release)
			synctest.Wait()
			ed.T.Keys <- ui.Key{Kind: ui.KeyKillLine}
			for _, k := range runes("a.txt") {
				ed.T.Keys <- k
			}
			ed.T.Keys <- ui.Key{Kind: ui.KeyEnter}
		}()
		if path, ok := browseWith(ed, dir, nil, fs, browseDirTimeout, make(chan struct{}, 1)); !ok || path != "a.txt" {
			t.Fatalf("after timed-out navigation got %q, %v; want a.txt", path, ok)
		}
	})
}

func TestBrowseBusySlots(t *testing.T) {
	t.Parallel()
	dir := browseTree(t)
	out, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	synctest.Test(t, func(t *testing.T) {
		keys := make(chan ui.Key, 8)
		ed := ui.NewEditor(&ui.Terminal{Keys: keys}, ui.NewPrinter(out), "")
		slots := make(chan struct{}, 4)
		started := make(chan struct{}, cap(slots)+1)
		release := make(chan struct{})
		releaseReads := sync.OnceFunc(func() {
			close(release)
			synctest.Wait()
		})
		defer releaseReads()
		fs := browseFS{func(p string) ([]os.DirEntry, error) {
			started <- struct{}{}
			<-release
			return os.ReadDir(p)
		}, os.Stat}
		readOutput := func() string {
			b, err := os.ReadFile(out.Name())
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
		cancelAfter := func(delay time.Duration) {
			go func() {
				<-time.After(delay)
				keys <- ui.Key{Kind: ui.KeyEsc}
			}()
		}
		for range cap(slots) {
			cancelAfter(browseDirTimeout + time.Nanosecond)
			browseWith(ed, dir, nil, fs, browseDirTimeout, slots)
		}
		if len(started) != 4 || !strings.Contains(readOutput(), "directory listing timed out") {
			t.Fatalf("want four timed-out reads still running, got %d reads", len(started))
		}
		done := make(chan struct{})
		go func() {
			browseWith(ed, dir, nil, fs, browseDirTimeout, slots)
			close(done)
		}()
		synctest.Wait()
		if !strings.Contains(readOutput(), "directory listing busy; try again") || len(started) != 4 {
			t.Errorf("want immediate busy notice and no extra read; reads=%d", len(started))
		}
		keys <- ui.Key{Kind: ui.KeyEsc}
		<-done
		releaseReads()
		if len(slots) != 0 {
			t.Fatalf("slots not released after reads finished: %d", len(slots))
		}
		for _, k := range append(runes("a.txt"), ui.Key{Kind: ui.KeyEnter}) {
			keys <- k
		}
		if path, ok := browseWith(ed, dir, nil, fs, browseDirTimeout, slots); !ok || path != "a.txt" {
			t.Fatalf("after recovery got %q, %v; want a.txt", path, ok)
		}
	})
}

func TestPickLine(t *testing.T) {
	lines := readLines(strings.NewReader("alpha\tfirst\n\nbeta\tsecond\r\n"))
	if len(lines) != 2 || lines[1] != "beta\tsecond" {
		t.Fatalf("lines %q", lines)
	}
	got, ok := pickLine(keyEditor(t, append(runes("sec"), ui.Key{Kind: ui.KeyEnter})...), lines, "> ", true, false)
	if !ok || got != "beta\tsecond" {
		t.Errorf("searching descriptions: %q %v", got, ok)
	}
	if _, ok := pickLine(keyEditor(t, append(runes("sec"), ui.Key{Kind: ui.KeyEsc})...), lines, "> ", false, false); ok {
		t.Error("names only: sec matches nothing, esc cancels")
	}
}

func TestPickIgnoresUnknownFlags(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	fs.String("p", "", "")
	fs.Bool("d", false, "")
	got := strings.Join(knownFlags(fs, []string{"--multi", "-p", "@ ", "--preview", "help", "-d", "--bind=x"}), "|")
	if got != "-p|@ |-d" {
		t.Errorf("got %q", got)
	}
}
