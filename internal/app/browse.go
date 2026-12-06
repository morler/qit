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
	dir := cwd
	var items []ui.PickItem
	list := func() *ui.PickList {
		items = readDir(dir, browseDirTimeout)
		prompt := "@ "
		if rel := relPath(cwd, dir); rel != "." {
			prompt += strings.TrimSuffix(rel, "/") + "/"
		}
		return &ui.PickList{Prompt: prompt, Items: items}
	}
	i, ok, _ := ed.Pick(*list(), ui.PickOptions{
		OnPick: func(i int) *ui.PickList {
			if !strings.HasSuffix(items[i].Name, "/") {
				return nil
			}
			dir = filepath.Join(dir, items[i].Name)
			return list()
		},
		OnBack: func() *ui.PickList {
			if filepath.Dir(dir) == dir {
				return nil
			}
			dir = filepath.Dir(dir)
			return list()
		},
	})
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

func isDirEntry(dir string, de os.DirEntry) bool {
	if de.Type()&os.ModeSymlink == 0 {
		return de.IsDir()
	}
	st, err := os.Stat(filepath.Join(dir, de.Name()))
	return err == nil && st.IsDir()
}
