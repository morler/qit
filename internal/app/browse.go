package app

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/paul-nameless/qit/internal/ui"
)

const browseDirTimeout = 2 * time.Second

func browseFiles(ed *ui.Editor, cwd string) (string, bool) {
	return browse(ed, cwd, nil)
}

type browseFS struct {
	readDir func(string) ([]os.DirEntry, error)
	stat    func(string) (os.FileInfo, error)
}

var browseSlots = make(chan struct{}, 4)

func browse(ed *ui.Editor, cwd string, onSpace func(string)) (string, bool) {
	return browseWith(ed, cwd, onSpace, browseFS{os.ReadDir, os.Stat}, browseDirTimeout, browseSlots)
}

func browseWith(ed *ui.Editor, cwd string, onSpace func(string), fs browseFS, timeout time.Duration, slots chan struct{}) (string, bool) {
	var items []ui.PickItem
	dir := cwd
	list := func(d string, check bool) *ui.PickList {
		prefix := "@ "
		if rel := relPath(cwd, d); rel != "." {
			prefix += strings.TrimSuffix(rel, "/") + "/"
		}
		return &ui.PickList{Prompt: prefix, Load: func(ctx context.Context) (func() *ui.PickList, string) {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			default:
				return nil, "directory listing busy; try again"
			}
			if ctx.Err() != nil || (check && !fs.isDir(d)) {
				return nil, ""
			}
			entries := fs.list(ctx, d)
			return func() *ui.PickList {
				dir, items = d, entries.Items
				entries.Prompt = prefix
				return entries
			}, ""
		}}
	}
	resolve := func(q string) *ui.PickList {
		q = strings.TrimSpace(strings.TrimLeft(q, "@"))
		if q == "" || !strings.HasSuffix(q, "/") {
			return nil
		}
		return list(filepath.Join(dir, strings.TrimSuffix(q, "/")), true)
	}
	opts := ui.PickOptions{
		LoadTimeout: timeout,
		OnFilter:    resolve,
		OnPick: func(i int) *ui.PickList {
			if !strings.HasSuffix(items[i].Name, "/") {
				return nil
			}
			return list(filepath.Join(dir, items[i].Name), false)
		},
		OnBack: func() *ui.PickList {
			if filepath.Dir(dir) == dir {
				return nil
			}
			return list(filepath.Dir(dir), false)
		},
	}
	var space bool
	var query string
	if onSpace != nil {
		opts.OnSpace = func(q string) { space, query = true, q }
	}
	i, ok, _ := ed.Pick(*list(cwd, false), opts)
	if space {
		if dir != cwd {
			prefix := strings.TrimSuffix(relPath(cwd, dir), "/") + "/"
			if query == "" {
				return prefix, true
			}
			query = prefix + query
		}
		onSpace(query)
	}
	if !ok {
		return "", false
	}
	path := relPath(cwd, filepath.Join(dir, items[i].Name))
	if strings.HasSuffix(items[i].Name, "/") {
		path += "/"
	}
	return path, true
}

func (fs browseFS) list(ctx context.Context, dir string) *ui.PickList {
	if ctx.Err() != nil {
		return &ui.PickList{}
	}
	des, err := fs.readDir(dir)
	if err != nil {
		return &ui.PickList{Status: "unreadable directory"}
	}
	items := make([]ui.PickItem, 0, len(des))
	for _, de := range des {
		if ctx.Err() != nil {
			return &ui.PickList{}
		}
		item := ui.PickItem{Name: de.Name()}
		if de.IsDir() || (de.Type()&os.ModeSymlink != 0 && fs.isDir(filepath.Join(dir, de.Name()))) {
			item = ui.PickItem{Name: de.Name() + "/", Color: ui.Blue}
		}
		items = append(items, item)
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Color != "" && items[j].Color == "" })
	return &ui.PickList{Items: items}
}

func (fs browseFS) isDir(p string) bool {
	st, err := fs.stat(p)
	return err == nil && st.IsDir()
}
