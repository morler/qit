package ui

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type PickItem struct {
	Name  string
	Desc  string
	Color string
}

type PickList struct {
	Prompt string
	Items  []PickItem
	Status string
	Load   func(context.Context) (func() *PickList, string)
}

type PickOptions struct {
	LoadTimeout time.Duration
	SearchDesc  bool
	OnPick      func(i int) *PickList
	OnBack      func() *PickList
	OnFilter    func(q string) *PickList
	OnErase     func()
	OnSpace     func(query string)
}

type match struct {
	idx   int
	score int
	pos   []int
}

type pickState struct {
	prompt string
	status string
	items  []PickItem
	opts   PickOptions
	query  []rune
	found  []match
	cur    int
	top    int
	nameW  int
}

const pickNameMax = 24

func (e *Editor) Pick(list PickList, opts PickOptions) (i int, ok, completed bool) {
	if len(list.Items) == 0 && list.Load == nil && opts.OnBack == nil {
		return -1, false, false
	}
	st := &pickState{opts: opts}
	if list.Load == nil {
		st.show(&list)
	}
	st.prompt = list.Prompt
	old, oldFinal := e.P.SetPrompt(func(width, height int) Frame { return st.frame(e.P, width, height) }, nil)
	defer e.P.SetPrompt(old, oldFinal)
	drain(e.Interrupt)
	in := pickInput{editor: e, queued: e.pendingKeys}
	e.pendingKeys = nil
	defer func() {
		if in.eof {
			in.queued = append(in.queued, Key{Kind: KeyEOF})
		}
		e.pendingKeys = in.queued
	}()
	var next *PickList
	if list.Load != nil {
		next = &list
	}
	clearQuery, cancelOnMiss := false, false
	for {
		if next != nil {
			loaded, status, canceled := in.load(next, opts.LoadTimeout, func() {
				e.P.Locked(func() { st.status = "loading…" })
				e.P.RenderPrompt()
			})
			if canceled || (loaded == nil && status == "" && cancelOnMiss) {
				return -1, false, false
			}
			e.P.Locked(func() {
				st.status = status
				if loaded != nil {
					if clearQuery {
						st.query = nil
					}
					st.show(loaded)
				}
			})
		}
		next, clearQuery, cancelOnMiss = nil, false, false
		e.P.RenderPrompt()
		k := in.key()
		if opts.OnSpace != nil && k.Kind == KeyRune && unicode.IsSpace(k.Rune) {
			if i, ok := st.selected(); ok && len(st.query) > 0 {
				return i, true, false
			}
			opts.OnSpace(string(st.query))
			return -1, false, false
		}
		switch k.Kind {
		case KeyEsc, KeyEOF:
			return -1, false, false
		case KeyEnter, KeyTab:
			i, ok := st.selected()
			if !ok {
				if opts.OnFilter == nil {
					continue
				}
				next = opts.OnFilter(string(st.query))
				if next == nil {
					return -1, false, false
				}
				clearQuery, cancelOnMiss = true, true
			} else if k.Kind == KeyTab || opts.OnPick == nil {
				return i, true, k.Kind == KeyTab
			} else if next = opts.OnPick(i); next == nil {
				return i, true, false
			}
		case KeyLeft, KeyBackspace:
			if opts.OnBack != nil && len(st.query) == 0 {
				next = opts.OnBack()
				break
			}
			if k.Kind == KeyBackspace && len(st.query) == 0 && opts.OnErase != nil {
				opts.OnErase()
				return -1, false, false
			}
			fallthrough
		default:
			e.P.Locked(func() { st.key(k) })
			if opts.OnFilter != nil {
				next = opts.OnFilter(string(st.query))
				clearQuery = true
			}
		}
	}
}

type pickInput struct {
	editor *Editor
	queued []Key
	eof    bool
}

func (in *pickInput) key() Key {
	select {
	case <-in.editor.Interrupt:
		in.queued = nil
		return Key{Kind: KeyEsc}
	default:
	}
	if len(in.queued) > 0 {
		k := in.queued[0]
		in.queued[0] = Key{}
		in.queued = in.queued[1:]
		return k
	}
	if in.eof {
		in.eof = false
		return Key{Kind: KeyEOF}
	}
	select {
	case <-in.editor.Interrupt:
		return Key{Kind: KeyEsc}
	case k := <-in.editor.T.Keys:
		return k
	}
}

func (in *pickInput) load(list *PickList, timeout time.Duration, loading func()) (*PickList, string, bool) {
	if list.Load == nil {
		return list, "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	type loadResult struct {
		apply  func() *PickList
		status string
	}
	result := make(chan loadResult, 1)
	go func() {
		apply, status := list.Load(ctx)
		result <- loadResult{apply, status}
	}()
	loading()
	timedOut := func() (*PickList, string, bool) {
		in.queued = nil
		return nil, "directory listing timed out", false
	}
	keys := in.editor.T.Keys
	for {
		if in.eof {
			if len(in.queued) == 0 {
				in.eof = false
				return nil, "", true
			}
			keys = nil
		}
		select {
		case <-ctx.Done():
			return timedOut()
		case loaded := <-result:
			if ctx.Err() != nil {
				return timedOut()
			}
			if loaded.apply == nil {
				return nil, loaded.status, false
			}
			return loaded.apply(), "", false
		case <-in.editor.Interrupt:
			in.queued = nil
			return nil, "", true
		case k := <-keys:
			switch k.Kind {
			case KeyEsc:
				in.queued = nil
				return nil, "", true
			case KeyEOF:
				in.eof = true
			default:
				if len(in.queued) < 256 {
					in.queued = append(in.queued, k)
				}
			}
		}
	}
}

func (st *pickState) show(list *PickList) {
	st.status = list.Status
	if list.Prompt != st.prompt {
		st.prompt, st.query, st.cur, st.top = list.Prompt, nil, 0, 0
	}
	st.items = list.Items
	st.nameW = 0
	for _, it := range st.items {
		st.nameW = max(st.nameW, min(displayWidth(it.Name), pickNameMax))
	}
	st.filter()
}

func (st *pickState) selected() (int, bool) {
	if st.cur < 0 || st.cur >= len(st.found) {
		return -1, false
	}
	return st.found[st.cur].idx, true
}

func (st *pickState) key(k Key) {
	switch k.Kind {
	case KeyRune:
		st.query = append(st.query, k.Rune)
	case KeyPaste:
		st.query = append(st.query, []rune(strings.Join(strings.Fields(k.Text), " "))...)
	case KeyBackspace:
		st.query = st.query[:max(len(st.query)-1, 0)]
	case KeyKillLine:
		st.query = nil
	case KeyKillWord:
		st.query = st.query[:wordLeft(st.query, len(st.query))]
	case KeyUp:
		st.cur = max(st.cur-1, 0)
		return
	case KeyDown:
		st.cur = min(st.cur+1, len(st.found)-1)
		return
	default:
		return
	}
	st.cur, st.top = 0, 0
	st.filter()
}

func (st *pickState) filter() {
	q := string(st.query)
	st.found = st.found[:0]
	for i, it := range st.items {
		text := it.Name
		if st.opts.SearchDesc && it.Desc != "" {
			text += " " + it.Desc
		}
		if score, pos, ok := fuzzy(q, text); ok {
			st.found = append(st.found, match{idx: i, score: score, pos: pos})
		}
	}
	if q != "" {
		sort.SliceStable(st.found, func(a, b int) bool { return st.found[a].score > st.found[b].score })
	}
	st.cur = min(st.cur, max(len(st.found)-1, 0))
}

func fuzzy(query, text string) (int, []int, bool) {
	if query == "" {
		return 0, nil, true
	}
	fold := !strings.ContainsFunc(query, unicode.IsUpper)
	q := make([]rune, 0, len(query))
	for _, c := range query {
		if !unicode.IsSpace(c) {
			q = append(q, c)
		}
	}
	t := []rune(text)
	pos := make([]int, 0, len(q))
	score, qi, prev := 0, 0, -2
	for ti := 0; ti < len(t) && qi < len(q); ti++ {
		a, b := t[ti], q[qi]
		if fold {
			a = unicode.ToLower(a)
		}
		if a != b {
			continue
		}
		switch {
		case ti == prev+1:
			score += 8
		case ti == 0 || !isWord(t[ti-1]):
			score += 6
		default:
			score -= min(ti-prev, 5)
		}
		pos = append(pos, ti)
		prev = ti
		qi++
	}
	if qi < len(q) {
		return 0, nil, false
	}
	return score - len(t)/8, pos, true
}

func (st *pickState) frame(p *Printer, width, height int) Frame {
	list := max(min(len(st.found), height*2/5), min(len(st.found), 3))
	st.top = scrollTop(st.top, st.cur, len(st.found), list)
	head := strings.Map(printable, st.prompt+string(st.query))
	rows := []string{truncateVisible(head, width-1)}
	status := st.status
	if status == "" {
		status = strconv.Itoa(len(st.found)) + "/" + strconv.Itoa(len(st.items))
	}
	rows = append(rows, p.Color(Dim, truncateVisible("  "+status, width-1)))
	for i := st.top; i < st.top+list && i < len(st.found); i++ {
		rows = append(rows, truncateVisible(st.row(p, st.found[i], i == st.cur), width-1))
	}
	return Frame{Rows: rows, Row: 0, Col: min(VisibleLen(head), width-1)}
}

func (st *pickState) row(p *Printer, m match, current bool) string {
	it := st.items[m.idx]
	base, mark := it.Color, "  "
	if current {
		base, mark = base+Bold, p.Color(Cyan, "▌ ")
	}
	var b strings.Builder
	for n, r := range []rune(it.Name) {
		r = printable(r)
		if !slices.Contains(m.pos, n) {
			b.WriteRune(r)
			continue
		}
		b.WriteString(p.Color(Green, string(r)))
		if p.TTY {
			b.WriteString(base)
		}
	}
	name := p.Color(base, b.String()) + strings.Repeat(" ", max(st.nameW-displayWidth(it.Name), 0))
	if it.Desc == "" {
		return mark + name
	}
	return mark + name + "  " + p.Color(Dim, strings.Map(printable, it.Desc))
}

func printable(r rune) rune {
	if unicode.IsControl(r) {
		return ' '
	}
	return r
}
