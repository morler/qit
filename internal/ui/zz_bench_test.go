package ui

import (
	"fmt"
	"testing"
)

func pickItems(n int) []PickItem {
	items := make([]PickItem, n)
	for i := range items {
		items[i] = PickItem{Name: fmt.Sprintf("internal/app/file_number_%05d.go", i)}
	}
	return items
}

func BenchmarkPickFilter(b *testing.B) {
	for _, n := range []int{1000, 20000} {
		b.Run(fmt.Sprintf("%d", n), func(b *testing.B) {
			st := &pickState{}
			list := &PickList{Items: pickItems(n)}
			st.show(list)
			q := "file"
			for b.Loop() {
				st.show(list)
				for _, r := range q {
					st.key(Key{Kind: KeyRune, Rune: r})
				}
			}
		})
	}
}
