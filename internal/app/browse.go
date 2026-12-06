package app

import (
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

func browse(ed *ui.Editor, cwd string, onSpace func(string)) (string, bool) {
	var items []ui.PickItem
	dir := cwd
	list := func(d string) *ui.PickList {
		dir = d
		items = readDir(d, browseDirTimeout)
		prefix := "@ "
		if rel := relPath(cwd, d); rel != "." {
			prefix += strings.TrimSuffix(rel, "/") + "/"
		}
		return &ui.PickList{Prompt: prefix, Items: items}
	}
	resolve := func(q string) *ui.PickList {
		q = strings.TrimSpace(strings.TrimLeft(q, "@"))
		if q == "" || !strings.HasSuffix(q, "/") {
			return nil
		}
		p := filepath.Join(dir, strings.TrimSuffix(q, "/"))
		if !isBrowseDir(p) {
			return nil
		}
		return list(p)
	}
	opts := ui.PickOptions{
		OnFilter: resolve,
		OnPick: func(i int) *ui.PickList {
			if !strings.HasSuffix(items[i].Name, "/") {
				return nil
			}
			return list(filepath.Join(dir, items[i].Name))
		},
		OnBack: func() *ui.PickList {
			if filepath.Dir(dir) == dir {
				return nil
			}
			return list(filepath.Dir(dir))
		},
	}
	var space bool
	var query string
	if onSpace != nil {
		opts.OnSpace = func(q string) { space, query = true, q }
	}
	i, ok, _ := ed.Pick(*list(cwd), opts)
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

func readDir(dir string, timeout time.Duration) []ui.PickItem {
	deadline := time.Time{}
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	des, err := os.ReadDir(dir)
	if err != nil {
		return []ui.PickItem{{Name: "unreadable directory"}}
	}
	items := make([]ui.PickItem, 0, len(des))
	for _, de := range des {
		if !deadline.IsZero() && time.Now().After(deadline) {
			return []ui.PickItem{{Name: "directory listing timed out"}}
		}
		item := ui.PickItem{Name: de.Name()}
		if isDirEntry(dir, de) {
			item = ui.PickItem{Name: de.Name() + "/", Color: ui.Blue}
		}
		items = append(items, item)
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Color != "" && items[j].Color == "" })
	return items
}

func isBrowseDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func isDirEntry(dir string, de os.DirEntry) bool {
	if de.Type()&os.ModeSymlink == 0 {
		return de.IsDir()
	}
	st, err := os.Stat(filepath.Join(dir, de.Name()))
	return err == nil && st.IsDir()
}
