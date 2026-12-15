package main

import "strings"

func isIdent(c byte) bool {
	return c == '_' || c == '$' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c >= 0x80
}

var regexAfter = map[string]bool{"return": true, "typeof": true, "case": true, "in": true, "of": true, "void": true, "delete": true, "throw": true, "new": true, "else": true, "do": true, "await": true, "yield": true, "instanceof": true}

type tmplFrame struct{ braces int }

type scanState struct {
	depth     int
	tmpl      []tmplFrame
	prev      byte
	prevWord  string
	lineStart bool
}

type scanner struct {
	src  string
	n    int
	out  strings.Builder
	last int
	st   scanState
}

func globalize(src string) string {
	s := scanner{src: src, n: len(src), st: scanState{prev: ';', lineStart: true}}
	for i := 0; i < s.n; {
		i = s.step(i)
	}
	s.out.WriteString(src[s.last:])
	return s.out.String()
}

func (s *scanner) step(i int) int {
	c := s.src[i]
	switch {
	case c == '\n':
		s.st.lineStart = true
		return i + 1
	case c == ' ' || c == '\t' || c == '\r':
		return i + 1
	case c == '/' && i+1 < s.n && s.src[i+1] == '/':
		return s.skipLineComment(i)
	case c == '/' && i+1 < s.n && s.src[i+1] == '*':
		return s.skipBlockComment(i)
	case c == '"' || c == '\'':
		i = s.skipString(i, c)
		s.setValue()
		return i
	case c == '`':
		return s.templateFrom(i + 1)
	case c == '/':
		return s.slash(i)
	case isIdent(c):
		return s.word(i)
	default:
		return s.punct(i)
	}
}

func (s *scanner) setValue() {
	s.st.prev, s.st.prevWord = 'v', ""
	s.st.lineStart = false
}

func (s *scanner) setWord(word string) {
	s.st.prev, s.st.prevWord = 'w', word
	s.st.lineStart = false
}

func (s *scanner) skipString(i int, q byte) int {
	for i++; i < s.n; i++ {
		switch s.src[i] {
		case '\\':
			i++
		case q, '\n':
			return i + 1
		}
	}
	return s.n
}

func (s *scanner) skipTemplate(i int) (int, bool) {
	for ; i < s.n; i++ {
		switch s.src[i] {
		case '\\':
			i++
		case '`':
			return i + 1, false
		case '$':
			if i+1 < s.n && s.src[i+1] == '{' {
				return i + 2, true
			}
		}
	}
	return s.n, false
}

func (s *scanner) templateFrom(i int) int {
	var open bool
	i, open = s.skipTemplate(i)
	if open {
		s.st.tmpl = append(s.st.tmpl, tmplFrame{})
		s.st.depth++
		s.st.prev, s.st.prevWord = '{', ""
	} else {
		s.st.prev, s.st.prevWord = 'v', ""
	}
	s.st.lineStart = false
	return i
}

func (s *scanner) skipLineComment(i int) int {
	for i < s.n && s.src[i] != '\n' {
		i++
	}
	return i
}

func (s *scanner) skipBlockComment(i int) int {
	j := strings.Index(s.src[i+2:], "*/")
	if j < 0 {
		return s.n
	}
	return i + j + 4
}

func (s *scanner) valueBeforeSlash() bool {
	if s.st.prev == 'v' || s.st.prev == ')' || s.st.prev == ']' {
		return true
	}
	return s.st.prev == 'w' && !regexAfter[s.st.prevWord]
}

func (s *scanner) slash(i int) int {
	if s.valueBeforeSlash() {
		s.st.prev, s.st.prevWord = '/', ""
		s.st.lineStart = false
		return i + 1
	}
	i = s.skipRegex(i)
	s.setValue()
	return i
}

func (s *scanner) skipRegex(i int) int {
	inClass := false
	for i++; i < s.n; i++ {
		ch := s.src[i]
		if ch == '\\' {
			i++
		} else if ch == '[' {
			inClass = true
		} else if ch == ']' {
			inClass = false
		} else if ch == '\n' || ch == '/' && !inClass {
			break
		}
	}
	i++
	for i < s.n && isIdent(s.src[i]) {
		i++
	}
	return i
}

func (s *scanner) word(i int) int {
	j := i
	for j < s.n && isIdent(s.src[j]) {
		j++
	}
	word := s.src[i:j]
	if s.statementStart() {
		s.rewriteDeclaration(i, j, word)
	}
	if c := s.src[i]; c >= '0' && c <= '9' {
		s.setValue()
	} else {
		s.setWord(word)
	}
	return j
}

func (s *scanner) statementStart() bool {
	st := &s.st
	if st.depth != 0 || st.prev == '.' {
		return false
	}
	if st.prev == ';' || st.prev == '}' {
		return true
	}
	return st.lineStart && !strings.ContainsRune("=,([{+-*%&|?:<>!.", rune(st.prev)) && !(st.prev == 'w' && regexAfter[st.prevWord])
}

func (s *scanner) rewriteDeclaration(i, j int, word string) {
	rest := strings.TrimLeft(s.src[j:], " \t")
	switch {
	case (word == "const" || word == "let") && rest != "" && (isIdent(rest[0]) || rest[0] == '{' || rest[0] == '['):
		s.out.WriteString(s.src[s.last:i])
		s.out.WriteString("var")
		s.last = j
	case word == "class" && rest != "" && isIdent(rest[0]):
		k := 0
		for k < len(rest) && isIdent(rest[k]) {
			k++
		}
		s.out.WriteString(s.src[s.last:i])
		s.out.WriteString("var " + rest[:k] + " = class")
		s.last = j
	}
}

func (s *scanner) punct(i int) int {
	c := s.src[i]
	switch c {
	case '{', '(', '[':
		s.st.depth++
		if c == '{' && len(s.st.tmpl) > 0 {
			s.st.tmpl[len(s.st.tmpl)-1].braces++
		}
	case ')', ']':
		s.st.depth--
	case '}':
		return s.closeBrace(i)
	}
	s.st.prev, s.st.prevWord = c, ""
	s.st.lineStart = false
	return i + 1
}

func (s *scanner) closeBrace(i int) int {
	if len(s.st.tmpl) == 0 {
		s.st.depth--
		return s.plainBrace(i)
	}
	top := len(s.st.tmpl) - 1
	if s.st.tmpl[top].braces == 0 {
		s.st.tmpl = s.st.tmpl[:top]
		s.st.depth--
		return s.templateFrom(i + 1)
	}
	s.st.tmpl[top].braces--
	s.st.depth--
	return s.plainBrace(i)
}

func (s *scanner) plainBrace(i int) int {
	s.st.prev, s.st.prevWord = '}', ""
	s.st.lineStart = false
	return i + 1
}
