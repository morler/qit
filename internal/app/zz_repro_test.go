package app

import (
	"testing"

	"github.com/paul-nameless/qit/internal/ui"
)

func TestReproAtSpace(t *testing.T) {
	dir := browseTree(t)
	keys := append(runes("a.txt"), ui.Key{Kind: ui.KeyRune, Rune: ' '})
	keys = append(keys, runes("hello")...)
	keys = append(keys, ui.Key{Kind: ui.KeyEnter})
	got, ok := browseFiles(keyEditor(t, keys...), dir)
	t.Logf("got %q ok=%v", got, ok)
}
