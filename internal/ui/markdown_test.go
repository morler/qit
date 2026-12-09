package ui

import (
	"os"
	"strings"
	"testing"
	"time"
)

func render(in string, width int) string {
	m := markdown{width: width}
	return m.feed(in) + m.flush()
}

func TestMarkdown(t *testing.T) {
	cases := []struct{ in, want string }{
		{"plain text\n", "plain text\n"},
		{"a **bold** b\n", "a " + Reset + Bold + "bold" + Reset + " b\n"},
		{"use `go test` now\n", "use " + Reset + Cyan + "go test" + Reset + " now\n"},
		{"## Title\n", Reset + Bold + "Title" + Reset + "\n"},
		{"## Heading **x**\n", Reset + Bold + "Heading x" + Reset + "\n"},
		{"#hashtag\n", "#hashtag\n"},
		{"- one\n  * two\n", "• one\n  • two\n"},
		{"**lead** in\n", Reset + Bold + "lead" + Reset + " in\n"},
		{"```go\nx := `a`\n```\nafter\n", Reset + Dim + "```go" + Reset + "\n" + Reset + Cyan + "x := `a`" + Reset + "\n" + Reset + Dim + "```" + Reset + "\nafter\n"},
		{"````md\n```go\nx\n```\n````\nafter **b**\n", Reset + Dim + "````md" + Reset + "\n" + Reset + Cyan + "```go" + Reset + "\n" + Reset + Cyan + "x" + Reset + "\n" + Reset + Cyan + "```" + Reset + "\n" + Reset + Dim + "````" + Reset + "\nafter " + Reset + Bold + "b" + Reset + "\n"},
		{"```go\ncode", Reset + Dim + "```go" + Reset + "\n" + Reset + Cyan + "code" + Reset},
		{"`**x**` y\n", Reset + Cyan + "**x**" + Reset + " y\n"},
		{"**a** `b", Reset + Bold + "a" + Reset + " `b"},
		{"open **bold\nnext\n", "open **bold\nnext\n"},
		{"f(**kwargs) and 2**10\n", "f(**kwargs) and 2**10\n"},
		{"match **/*.go\n", "match **/*.go\n"},
		{"***\n", "***\n"},
		{"2 * 3\n", "2 * 3\n"},
		{"tail *", "tail *"},
		{"-", "-"},
		{"see [Sol results](https://x.ai/a_(b)) now\n", "see [" + Reset + Link + "Sol results" + Reset + "](https://x.ai/a_(b)) now\n"},
		{"[**a** `b`](u)\n", "[" + Reset + Link + Reset + Bold + Link + "a" + Reset + Link + " " + Reset + Cyan + Link + "b" + Reset + Link + Reset + "](u)\n"},
		{"[exit code 1] and [] and [x] (y) and [a](\n", "[exit code 1] and [] and [x] (y) and [a](\n"},
		{"`[a](b)` [c](d", Reset + Cyan + "[a](b)" + Reset + " [c](d"},
		{"[a [b](c)\n", "[" + Reset + Link + "a [b" + Reset + "](c)\n"},
	}
	for _, c := range cases {
		if got := render(c.in, 0); got != c.want {
			t.Errorf("%q:\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

func TestMarkdownStreaming(t *testing.T) {
	cases := []struct{ in, want string }{
		{"# Plan\n\n- **step** one with `code`\n- two\n\n```sh\ngo test ./...\n```\ndone *", "Plan\n\n• step one with code\n• two\n\n```sh\ngo test ./...\n```\ndone *"},
		{"text ** and ``` mid\n   ```\nraw **x**\n```\n", "text ** and ``` mid\n   ```\nraw **x**\n```\n"},
		{"| a | **b** |\n|---|:-:|\n| 1 | `2` |\ntail\n| x |", "┌───┬───┐\n│ a │ b │\n├───┼───┤\n│ 1 │ 2 │\n└───┴───┘\ntail\n| x |"},
		{"**日本** 🙂 `é`\n| 日本 | ✅ |\n|---|---|\n| x | y |\n", "日本 🙂 é\n┌──────┬────┐\n│ 日本 │ ✅ │\n├──────┼────┤\n│ x    │ y  │\n└──────┴────┘\n"},
	}
	for _, c := range cases {
		whole := render(c.in, 0)
		var m markdown
		got := ""
		for i := 0; i < len(c.in); i++ {
			got += m.feed(c.in[i : i+1])
		}
		got += m.flush()
		if got != whole {
			t.Errorf("%q:\n byte-by-byte %q\n whole        %q", c.in, got, whole)
		}
		if plain := stripANSI(whole); plain != c.want {
			t.Errorf("%q:\n got  %q\n want %q", c.in, plain, c.want)
		}
	}
}

func TestMarkdownTable(t *testing.T) {
	cases := []struct {
		name, in, want string
		width          int
	}{
		{"aligned", "Before\n| Name | Qty |\n|:-----|----:|\n| **apple** | 3 |\n| 日本 | 12 |\n\nAfter\n", "Before\n┌───────┬─────┐\n│ Name  │ Qty │\n├───────┼─────┤\n│ apple │   3 │\n│ 日本  │  12 │\n└───────┴─────┘\n\nAfter\n", 0},
		{"short row padded", "| a | b |\n|---|---|\n| 1 |\n", "┌───┬───┐\n│ a │ b │\n├───┼───┤\n│ 1 │   │\n└───┴───┘\n", 0},
		{"exact width", "| ab | cd |\n|---|---|\n", "┌────┬────┐\n│ ab │ cd │\n└────┴────┘\n", 11},
	}
	for _, c := range cases {
		if got := stripANSI(render(c.in, c.width)); got != c.want {
			t.Errorf("%s: got\n%s\nwant\n%s", c.name, got, c.want)
		}
	}
}

func TestMarkdownTableWrap(t *testing.T) {
	cases := []struct {
		name, in, want string
		width          int
	}{
		{"mixed pipes", "a | b |\n| :---: | ---:\nx | 2\nlast\n", "┌───┬───┐\n│ a │ b │\n├───┼───┤\n│ x │ 2 │\n└───┴───┘\nlast\n", 9},
		{"center across lines", "abcde | v\n:---: | ---:\nx | z\n", "┌─────┬───┐\n│ abc │ v │\n│ de  │   │\n├─────┼───┤\n│  x  │ z │\n└─────┴───┘\n", 11},
		{"wide glyphs", "項 | A\n--- | ---:\n⚠️日本語 | 42\n", "┌─────┬────┐\n│ 項  │  A │\n├─────┼────┤\n│ ⚠️  │ 42 │\n│ 日  │    │\n│ 本  │    │\n│ 語  │    │\n└─────┴────┘\n", 12},
		{"word wrap", "a | b\n--- | ---\nalpha beta | x\n", "┌────────┬───┐\n│ a      │ b │\n├────────┼───┤\n│ alpha  │ x │\n│ beta   │   │\n└────────┴───┘\n", 14},
		{"vertical", "項目 | 數量\n--- | ---:\n日本 | 12\n東京 | 34", "項目:\n日本\n數量:\n12\n\n項目:\n東京\n數量:\n34\n", 6},
		{"one column", "| a |\n---\n| 1 |\n", "┌───┐\n│ a │\n├───┤\n│ 1 │\n└───┘\n", 5},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			whole := render(c.in, c.width)
			if got := stripANSI(whole); got != c.want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, c.want)
			}
			for size := 1; size <= 4; size++ {
				var b strings.Builder
				m := markdown{width: c.width}
				for i := 0; i < len(c.in); i += size {
					b.WriteString(m.feed(c.in[i:min(i+size, len(c.in))]))
				}
				b.WriteString(m.flush())
				if b.String() != whole {
					t.Errorf("chunks of %d: got %q, want %q", size, b.String(), whole)
				}
			}
		})
	}
}

func TestMarkdownTableWrapStyles(t *testing.T) {
	red := "\x1b[31m"
	in := "a | b\n--- | ---\n**日本** | " + red + "xy" + Reset + "z\n`abcd` | ok\n"
	m := markdown{width: 11, base: Dim + Italic}
	got := m.feed(in) + m.flush()
	for _, want := range []string{Bold + "日", Bold + "本", Cyan + "ab", Cyan + "cd", red + "xy"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing styled fragment %q in %q", want, got)
		}
	}
	for _, line := range strings.Split(got, "\n") {
		if width := VisibleLen(line); width > 0 && !strings.Contains(line, Dim+Italic) {
			t.Errorf("line lost its reasoning style: %q", line)
		}
		if width := VisibleLen(line); width > 11 {
			t.Errorf("line width %d > 11: %q", width, line)
		}
	}
}

func TestWrapCellPreservesContent(t *testing.T) {
	red := "\x1b[31m"
	in := "a  " + red + "⚠" + Reset + "️ " + red + "日本語" + Reset + " e\u0301"
	for width := 2; width <= 10; width++ {
		lines := wrapCell(in, width)
		if got := stripANSI(strings.Join(lines, "")); got != stripANSI(in) {
			t.Errorf("width %d: lost content in %q", width, lines)
		}
		for _, line := range lines {
			if VisibleLen(line) > width {
				t.Errorf("width %d: line too wide: %q", width, line)
			}
		}
	}
}

func TestMarkdownTableFallbacks(t *testing.T) {
	cases := []struct {
		name, in string
		width    int
	}{
		{"no separator", "| a | b |\n| c | d |\n", 0},
		{"short separator", "| a | b |\n|:-:|\n| 1 | 2 |\n", 0},
		{"long separator", "a | b\n--- | --- | ---\n1 | 2\n", 0},
		{"ordinary pipes", "condition a | b\nnot a separator | at all\n", 0},
		{"escaped pipe", "a \\| b\n---\n", 0},
		{"fenced code", "~~~\na | b\n--- | ---\nx | y\n~~~\n", 0},
		{"backtick code", "```\na | b\n--- | ---\nx | y\n```\n", 0},
		{"indented code", "    a | b\n    --- | ---\n    x | y\n", 0},
		{"extra cells", "| a | b |\n|---|---|\n| 1 | 2 | 3 |\n", 0},
		{"pipe text", "| **x** |\n", 0},
		{"thematic break", "regular text\n---\nnext paragraph\n", 0},
		{"bad separator", "a | b\n--- | no\n1 | 2\n", 0},
	}
	for _, c := range cases {
		if got := stripANSI(render(c.in, c.width)); got != c.in {
			t.Errorf("%s: got %q want raw %q", c.name, got, c.in)
		}
	}
}

func TestSplitRow(t *testing.T) {
	got := splitRow(`| a | b \| c | |`)
	want := []string{"a", "b | c", ""}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestDisplayWidth(t *testing.T) {
	cases := map[string]int{"abc": 3, "日本": 4, "é": 1, "e\u0301": 1, "🙂": 2, "✓": 1, "✅": 2, "🟢": 2, "⚠️": 2, Bold + "日本" + Reset: 4}
	for s, want := range cases {
		if got := VisibleLen(s); got != want {
			t.Errorf("%q: got %d want %d", s, got, want)
		}
	}
}

func TestTruncateVisible(t *testing.T) {
	cases := []struct {
		in    string
		width int
		want  string
	}{
		{"short", 10, "short"},
		{"abcd日", 5, "abcd…"},
		{"ab日本語", 5, "ab日…"},
		{Bold + "abcdef" + Reset, 4, "abc…"},
	}
	for _, c := range cases {
		got := truncateVisible(c.in, c.width)
		if plain := stripANSI(got); plain != c.want {
			t.Errorf("%q/%d: got %q want %q", c.in, c.width, plain, c.want)
		}
		if VisibleLen(got) > c.width {
			t.Errorf("%q/%d: %q wider than limit", c.in, c.width, got)
		}
	}
}

func testPrinter(t *testing.T, tty bool) (*Printer, func() string) {
	f, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	p := NewPrinter(f)
	p.TTY = tty
	return p, func() string {
		data, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
}

func TestPrinterRawWithoutTTY(t *testing.T) {
	p, out := testPrinter(t, false)
	in := "# **a** `b`\na | b\n--- | ---\n1 | 2\n"
	p.Text(in)
	p.EndBlock()
	if got := out(); got != in {
		t.Errorf("got %q", got)
	}
}

func TestPrinterFlushesBeforeToolLine(t *testing.T) {
	p, out := testPrinter(t, true)
	p.Text("hi\na | b")
	p.Text("\n--- | ---\n1 | 2")
	p.ToolStart("t1", "bash")
	p.ToolDone("t1", true, "bash done")
	got := stripANSI(out())
	table, tool := strings.Index(got, "─"), strings.Index(got, "bash done")
	if table < 0 || tool < 0 || table > tool {
		t.Errorf("table must print before tool line: %q", got)
	}
}

func TestPrinterInfoFlushesHeldTable(t *testing.T) {
	p, out := testPrinter(t, true)
	p.Text("a | b\n--- | ---\n1 | 2")
	p.Info("queued")
	p.Text("next\n")
	p.EndBlock()
	want := "┌───┬───┐\n│ a │ b │\n├───┼───┤\n│ 1 │ 2 │\n└───┴───┘\nqueued\nnext\n"
	if got := stripANSI(out()); got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestPrinterEndBlockFlushesHeld(t *testing.T) {
	p, out := testPrinter(t, true)
	p.Text("x\n-")
	p.EndBlock()
	if got := stripANSI(out()); got != "x\n-\n" {
		t.Errorf("got %q", got)
	}
}

func TestPrinterInfoKeepsFence(t *testing.T) {
	p, out := testPrinter(t, true)
	p.Text("```go\nx")
	p.Info("queued: hello")
	p.Text("\n- y\n```\nafter\n")
	p.EndBlock()
	got := stripANSI(out())
	if !strings.Contains(got, "- y") || strings.Contains(got, "• y") || !strings.Contains(got, "queued: hello") {
		t.Errorf("fence state lost after info line: %q", got)
	}
	if strings.Contains(out(), Cyan+"after") {
		t.Errorf("prose after closing fence is styled as code: %q", out())
	}
}

func TestMarkdownChunkIndependent(t *testing.T) {
	inputs := []string{
		"The **key**s and **API**s\n",
		"```go\nx\n``` js\n# still code\n```\nafter\n",
		"# x ******|y**z\n",
		"- ```js\n# not heading\n* x\n```\nafter **b**\n",
		"1. ```bash\nls\n```\n2024 was **good**\n",
		"\t```go\n# c\n\t```\ndone\n",
		"see `foo` and ``` run\n",
		"links [Sol](https://a.b/c) and [x] [y](z) [open\n",
		"[**b** `c`](u) end [d](e",
	}
	for _, in := range inputs {
		whole := render(in, 0)
		for size := 1; size <= 4; size++ {
			var m markdown
			got := ""
			for i := 0; i < len(in); i += size {
				got += m.feed(in[i:min(i+size, len(in))])
			}
			got += m.flush()
			if got != whole {
				t.Errorf("%q split %d:\n got  %q\n whole %q", in, size, got, whole)
			}
		}
	}
}

func TestMarkdownFenceAfterListMarker(t *testing.T) {
	cases := []struct{ in, want string }{
		{"- ```js\n# not heading\n```\nafter **b**\n", Reset + Dim + "- ```js" + Reset + "\n" + Reset + Cyan + "# not heading" + Reset + "\n" + Reset + Dim + "```" + Reset + "\nafter " + Reset + Bold + "b" + Reset + "\n"},
		{"\t```go\n# c\n\t```\n", Reset + Dim + "\t```go" + Reset + "\n" + Reset + Cyan + "# c" + Reset + "\n" + Reset + Dim + "\t```" + Reset + "\n"},
		{"The **key**s\n", "The **key**s\n"},
		{"2024 was\n1.5 x\n", "2024 was\n1.5 x\n"},
	}
	for _, c := range cases {
		if got := render(c.in, 0); got != c.want {
			t.Errorf("%q:\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

func TestPrinterBreakLineEndsMarkdownLine(t *testing.T) {
	p, out := testPrinter(t, true)
	p.Text("Done.")
	p.Info("queued")
	p.Text("## Plan\nsee `foo")
	p.Info("queued")
	p.Text("bar` ok\n")
	p.EndBlock()
	got := stripANSI(out())
	want := "Done.\nqueued\nPlan\nsee `foo\nqueued\nbar` ok\n"
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestMarkdownLongInlineSpans(t *testing.T) {
	long := strings.Repeat("word ", 40000)
	for _, marker := range []string{"`", "**"} {
		in := "a " + marker + "b " + long + "\n"
		m := markdown{width: 80}
		start := time.Now()
		for i := 0; i < len(in); i += 5 {
			m.feed(in[i:min(i+5, len(in))])
		}
		m.flush()
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("%s: an unclosed marker on a long line took %v", marker, d)
		}
	}
	span := strings.Repeat("y", maxInlineSpan+200)
	want := "run " + Reset + Cyan + span + Reset + " and then " + Reset + Cyan + "foo" + Reset + " to apply\n"
	if got := render("run `"+span+"` and then `foo` to apply\n", 0); got != want {
		t.Errorf("a code span past the look-ahead shifted the later spans:\n%q", got[len(got)-60:])
	}
}

func TestPrinterReasoningMarkdownStaysDim(t *testing.T) {
	p, out := testPrinter(t, true)
	p.Reasoning("**Confirming Matches**\n\nI've confirmed 142 of `152` na")
	p.Reasoning("mes.\n")
	p.Text("done")
	p.EndBlock()
	got := out()
	base := Dim + Italic
	for _, want := range []string{base + Bold + "Confirming Matches", base + Cyan + "152", base + "I've confirmed 142 of ", "mes."} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	if strings.Contains(got, "**") || strings.Contains(got, "`") {
		t.Errorf("markers left in %q", got)
	}
	if i := strings.Index(got, "done"); i < 0 || strings.Contains(got[strings.LastIndex(got[:i], Reset):i], Dim) {
		t.Errorf("answer printed dim: %q", got)
	}
	p, out = testPrinter(t, false)
	p.Reasoning("**a** `b`\n")
	p.EndBlock()
	if got := out(); got != "**a** `b`\n\n" && got != "**a** `b`\n" {
		t.Errorf("non-tty reasoning changed: %q", got)
	}
}
