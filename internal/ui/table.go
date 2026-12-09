package ui

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type align int

const (
	alignLeft align = iota
	alignCenter
	alignRight
)

func renderTable(lines []string, width int) string {
	if len(lines) < 2 {
		return rawLines(lines)
	}
	header := splitRow(lines[0])
	aligns := parseAligns(splitRow(lines[1]))
	rows := [][]string{styleCells(header, true)}
	for _, l := range lines[2:] {
		cells := splitRow(l)
		if len(cells) > len(header) {
			return rawLines(lines)
		}
		rows = append(rows, styleCells(fitCells(cells, len(header)), false))
	}
	widths := columnWidths(rows, width)
	if widths == nil {
		return renderTableList(rows, width)
	}
	var b strings.Builder
	writeRule(&b, widths, "┌", "┬", "┐")
	for i, row := range rows {
		writeTableRow(&b, row, widths, aligns)
		if i == 0 && len(rows) > 1 {
			writeRule(&b, widths, "├", "┼", "┤")
		}
	}
	writeRule(&b, widths, "└", "┴", "┘")
	return b.String()
}

func writeTableRow(b *strings.Builder, row []string, widths []int, aligns []align) {
	cells := make([][]string, len(row))
	height := 0
	for j, cell := range row {
		cells[j] = wrapCell(cell, widths[j])
		height = max(height, len(cells[j]))
	}
	for i := range height {
		b.WriteString(Dim + "│" + Reset)
		for j, lines := range cells {
			s := ""
			if i < len(lines) {
				s = lines[i]
			}
			b.WriteString(" " + pad(s, widths[j], aligns[j]) + " " + Dim + "│" + Reset)
		}
		b.WriteByte('\n')
	}
}

func writeRule(b *strings.Builder, widths []int, left, joint, right string) {
	b.WriteString(Dim + left)
	for i, w := range widths {
		if i > 0 {
			b.WriteString(joint)
		}
		b.WriteString(strings.Repeat("─", w+2))
	}
	b.WriteString(right + Reset + "\n")
}

func renderTableList(rows [][]string, width int) string {
	var b strings.Builder
	header := rows[0]
	if len(rows) == 1 {
		for _, key := range header {
			writeCellLines(&b, key, width)
		}
		return b.String()
	}
	for i, row := range rows[1:] {
		if i > 0 {
			b.WriteByte('\n')
		}
		for j, cell := range row {
			key := header[j]
			if VisibleLen(key) == 0 {
				key = Bold + "Column " + strconv.Itoa(j+1) + Reset
			}
			key += ":"
			if VisibleLen(key)+1+VisibleLen(cell) <= width {
				writeCellLines(&b, key+" "+cell, width)
				continue
			}
			writeCellLines(&b, key, width)
			if VisibleLen(cell) > 0 {
				writeCellLines(&b, cell, width)
			}
		}
	}
	return b.String()
}

func writeCellLines(b *strings.Builder, s string, width int) {
	for _, line := range wrapCell(s, width) {
		b.WriteString(line + "\n")
	}
}

func rawLines(lines []string) string {
	return strings.Join(lines, "\n") + "\n"
}

func isSeparator(line string) bool {
	cells := splitRow(line)
	for _, c := range cells {
		c = strings.TrimSuffix(strings.TrimPrefix(c, ":"), ":")
		if c == "" || strings.Trim(c, "-") != "" {
			return false
		}
	}
	return len(cells) > 0
}

func hasPipe(line string) bool {
	for i := 0; i < len(line); i++ {
		if line[i] == '\\' && i+1 < len(line) && line[i+1] == '|' {
			i++
		} else if line[i] == '|' {
			return true
		}
	}
	return false
}

func splitRow(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	if strings.HasSuffix(line, "|") && !strings.HasSuffix(line, `\|`) {
		line = line[:len(line)-1]
	}
	var cells []string
	var cur strings.Builder
	for i := 0; i < len(line); i++ {
		switch {
		case line[i] == '\\' && i+1 < len(line) && line[i+1] == '|':
			cur.WriteByte('|')
			i++
		case line[i] == '|':
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteByte(line[i])
		}
	}
	return append(cells, strings.TrimSpace(cur.String()))
}

func parseAligns(cells []string) []align {
	aligns := make([]align, len(cells))
	for i, c := range cells {
		switch {
		case strings.HasPrefix(c, ":") && strings.HasSuffix(c, ":"):
			aligns[i] = alignCenter
		case strings.HasSuffix(c, ":"):
			aligns[i] = alignRight
		}
	}
	return aligns
}

func fitCells(cells []string, n int) []string {
	return append(cells, make([]string, n-len(cells))...)
}

func styleCells(cells []string, header bool) []string {
	out := make([]string, len(cells))
	for i, c := range cells {
		m := markdown{line: linePlain}
		if header {
			m.line = lineHeading
			m.style()
		}
		prefix := m.out.String()
		out[i] = prefix + m.feed(strings.ReplaceAll(c, "\t", "    ")) + m.flush()
	}
	return out
}

func columnWidths(rows [][]string, width int) []int {
	n := len(rows[0])
	want, floor := make([]int, n), make([]int, n)
	budget := width - 3*n - 1
	lo, hi := 1, 1
	for _, row := range rows {
		for j, c := range row {
			plain := stripANSI(c)
			want[j] = max(want[j], 1, displayWidth(plain))
			hi = max(hi, want[j])
			floor[j] = max(floor[j], 1, widestUnit(plain))
		}
	}
	if width <= 0 || sumWidths(want, floor, hi) <= budget {
		return want
	}
	if sumWidths(want, floor, lo) > budget {
		return nil
	}
	for lo+1 < hi {
		mid := lo + (hi-lo)/2
		if sumWidths(want, floor, mid) <= budget {
			lo = mid
		} else {
			hi = mid
		}
	}
	left := budget - sumWidths(want, floor, lo)
	for j, w := range want {
		want[j] = max(floor[j], min(w, lo))
		if left > 0 && floor[j] <= lo && want[j] < w {
			want[j]++
			left--
		}
	}
	return want
}

func sumWidths(want, floor []int, limit int) int {
	total := 0
	for j, w := range want {
		total += max(floor[j], min(w, limit))
	}
	return total
}

func widestUnit(s string) int {
	widest := 0
	for s != "" {
		n, w, _ := cellUnit(s)
		widest = max(widest, w)
		s = s[n:]
	}
	return widest
}

func cellUnit(s string) (n, width int, space bool) {
	r, n := utf8.DecodeRuneInString(s)
	space = unicode.IsSpace(r)
	for i := n; i < len(s); {
		if s[i] == '\x1b' {
			i = escEnd(s, i)
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if runeWidth(r) != 0 {
			break
		}
		i += size
		n = i
	}
	return n, VisibleLen(s[:n]), space
}

func cellLineEnd(s string, width int) int {
	visible, wordEnd := 0, 0
	for i := 0; i < len(s); {
		if s[i] == '\x1b' {
			i = escEnd(s, i)
			continue
		}
		n, w, space := cellUnit(s[i:])
		if visible > 0 && visible+w > width {
			if wordEnd > 0 {
				return wordEnd
			}
			return i
		}
		if space && visible > 0 {
			wordEnd = i + n
		}
		i += n
		visible += w
	}
	return len(s)
}

func wrapCell(s string, width int) []string {
	if VisibleLen(s) <= width && !strings.ContainsRune(s, '\x1b') {
		return []string{s}
	}
	var lines []string
	var style strings.Builder
	for s != "" {
		end := cellLineEnd(s, width)
		part := s[:end]
		line := style.String() + part
		for i := strings.IndexByte(part, '\x1b'); i >= 0; i = strings.IndexByte(part, '\x1b') {
			end := escEnd(part, i)
			seq := part[i:end]
			if seq == Reset || seq == "\x1b[m" {
				style.Reset()
			} else if strings.HasPrefix(seq, "\x1b[") && strings.HasSuffix(seq, "m") {
				style.WriteString(seq)
			}
			part = part[end:]
		}
		if style.Len() > 0 {
			line += Reset
		}
		lines = append(lines, line)
		s = s[end:]
	}
	return lines
}

func pad(s string, width int, a align) string {
	gap := width - VisibleLen(s)
	switch a {
	case alignRight:
		return strings.Repeat(" ", gap) + s
	case alignCenter:
		return strings.Repeat(" ", gap/2) + s + strings.Repeat(" ", gap-gap/2)
	}
	return s + strings.Repeat(" ", gap)
}
