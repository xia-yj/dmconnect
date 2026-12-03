package sqlscript

import (
	"strings"
	"unicode"
)

var (
	alwaysDangerous        = set("DROP", "TRUNCATE", "ALTER", "GRANT", "REVOKE", "RENAME", "MERGE")
	dangerousCreateTargets = set("USER", "ROLE", "LOGIN", "PROFILE")
	dmlVerbs               = set("DELETE", "UPDATE")

	readVerbs = set("SELECT", "WITH", "SHOW", "DESC", "DESCRIBE", "EXPLAIN", "VALUES")
	// INTO 覆盖 SELECT ... INTO；UPDATE 顺带拒绝 FOR UPDATE 加锁。
	writeWords = set("INSERT", "UPDATE", "DELETE", "MERGE", "UPSERT", "INTO", "CREATE", "DROP", "ALTER", "TRUNCATE",
		"RENAME", "GRANT", "REVOKE", "CALL", "EXEC", "EXECUTE", "LOCK", "COPY", "COMMIT", "ROLLBACK",
		"SAVEPOINT", "SET", "LOAD", "HANDLER", "DO")
)

func set(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

// FindDangerous 返回可能造成数据丢失或权限变更的语句：DROP、TRUNCATE、ALTER、GRANT、
// 没有 WHERE 的 DELETE/UPDATE、CREATE USER 等。
func FindDangerous(statements []string) []string {
	var result []string
	for _, s := range statements {
		if IsDangerous(s) {
			result = append(result, s)
		}
	}
	return result
}

func IsDangerous(sql string) bool {
	tokens := tokenizeTopLevel(StripLeadingComments(sql))
	var words []string
	for _, t := range tokens {
		if t.kind == wordToken {
			words = append(words, t.value)
		}
	}
	verbIndex := -1
	for i, w := range words {
		if w == "WITH" {
			continue
		}
		if alwaysDangerous[w] || dmlVerbs[w] || w == "CREATE" {
			verbIndex = i
			break
		}
	}
	if verbIndex < 0 {
		return false
	}
	verb := words[verbIndex]
	if alwaysDangerous[verb] {
		return true
	}
	if verb == "CREATE" {
		target := wordAt(words, verbIndex+1)
		if target == "OR" && wordAt(words, verbIndex+2) == "REPLACE" {
			target = wordAt(words, verbIndex+3)
		}
		return dangerousCreateTargets[target]
	}
	return !hasTopLevelWhere(tokens)
}

// FindWritable 返回不是纯查询的语句，供 MCP 只读模式拦截。宁可误拒也不放行。
func FindWritable(statements []string) []string {
	var result []string
	for _, s := range statements {
		if !IsReadOnly(s) {
			result = append(result, s)
		}
	}
	return result
}

func IsReadOnly(sql string) bool {
	words := allWords(sql)
	if len(words) == 0 || !readVerbs[words[0]] {
		return false
	}
	for _, w := range words {
		if writeWords[w] {
			return false
		}
	}
	return true
}

func wordAt(words []string, i int) string {
	if i >= 0 && i < len(words) {
		return words[i]
	}
	return ""
}

type tokenKind int

const (
	wordToken tokenKind = iota
	commaToken
	otherToken
)

type token struct {
	kind  tokenKind
	value string
}

func hasTopLevelWhere(tokens []token) bool {
	inSetList := false
	var previous *token
	for i := range tokens {
		t := tokens[i]
		if t.kind == wordToken && t.value == "SET" {
			inSetList = true
			previous = &tokens[i]
			continue
		}
		if t.kind == wordToken && t.value == "WHERE" {
			if !inSetList {
				return true
			}
			// UPDATE t SET where = 1：WHERE 紧跟在 SET 或逗号后面时是列名。
			if previous != nil && ((previous.kind == wordToken && previous.value == "SET") || previous.kind == commaToken) {
				previous = &tokens[i]
				continue
			}
			return true
		}
		previous = &tokens[i]
	}
	return false
}

func isWordStart(r rune) bool { return unicode.IsLetter(r) || r == '_' }
func isWordPart(r rune) bool  { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' }

// tokenizeTopLevel 只保留括号外的单词、逗号和其他符号，跳过注释和引号内容。
func tokenizeTopLevel(sql string) []token {
	src := []rune(sql)
	var tokens []token
	depth := 0
	i := 0
	for i < len(src) {
		c := src[i]
		var next rune
		if i+1 < len(src) {
			next = src[i+1]
		}
		switch {
		case unicode.IsSpace(c):
			i++
		case c == '-' && next == '-':
			i = skipLine(src, i+2)
		case c == '/' && next == '*':
			i = skipBlock(src, i+2)
		case c == '\'' || c == '"':
			i = skipQuoted(src, i, c)
			if depth == 0 {
				tokens = append(tokens, token{kind: otherToken})
			}
		case c == '(':
			depth++
			i++
		case c == ')':
			if depth > 0 {
				depth--
			}
			i++
		case depth > 0:
			i++
		case c == ',':
			tokens = append(tokens, token{kind: commaToken, value: ","})
			i++
		case isWordStart(c):
			start := i
			i++
			for i < len(src) && isWordPart(src[i]) {
				i++
			}
			tokens = append(tokens, token{kind: wordToken, value: strings.ToUpper(string(src[start:i]))})
		default:
			tokens = append(tokens, token{kind: otherToken, value: string(c)})
			i++
		}
	}
	return tokens
}

// allWords 返回所有单词，包括括号和子查询里的。
func allWords(sql string) []string {
	src := []rune(sql)
	var words []string
	i := 0
	for i < len(src) {
		c := src[i]
		var next rune
		if i+1 < len(src) {
			next = src[i+1]
		}
		switch {
		case c == '-' && next == '-':
			i = skipLine(src, i+2)
		case c == '/' && next == '*':
			i = skipBlock(src, i+2)
		case c == '\'' || c == '"':
			i = skipQuoted(src, i, c)
		case isWordStart(c):
			start := i
			i++
			for i < len(src) && isWordPart(src[i]) {
				i++
			}
			words = append(words, strings.ToUpper(string(src[start:i])))
		default:
			i++
		}
	}
	return words
}

func skipLine(src []rune, i int) int {
	for i < len(src) && src[i] != '\n' {
		i++
	}
	if i < len(src) {
		i++
	}
	return i
}

func skipBlock(src []rune, i int) int {
	for i+1 < len(src) {
		if src[i] == '*' && src[i+1] == '/' {
			return i + 2
		}
		i++
	}
	return len(src)
}

func skipQuoted(src []rune, i int, quote rune) int {
	cursor := i + 1
	for cursor < len(src) {
		if src[cursor] == quote {
			if cursor+1 < len(src) && src[cursor+1] == quote {
				cursor += 2
				continue
			}
			return cursor + 1
		}
		cursor++
	}
	return len(src)
}
