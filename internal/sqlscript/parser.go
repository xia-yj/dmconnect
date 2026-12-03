// Package sqlscript 拆分达梦 SQL 脚本，并识别危险语句和只读语句。
//
// 偏移量按 UTF-16 代码单元计算，和前端编辑器（JS 字符串下标）一致。
package sqlscript

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
)

// Statement 是脚本里的一条语句，Start/End 为 UTF-16 偏移。
type Statement struct {
	SQL   string
	Start int
	End   int
}

var proceduralPrefix = regexp.MustCompile(`(?is)^(?:CREATE\s+(?:OR\s+REPLACE\s+)?(?:PROCEDURE|FUNCTION|TRIGGER|PACKAGE(?:\s+BODY)?|TYPE(?:\s+BODY)?)|DECLARE\b|BEGIN\b)`)

type state int

const (
	normal state = iota
	singleQuote
	doubleQuote
	lineComment
	blockComment
)

// Split 拆分脚本：普通语句以分号结束；过程、函数、触发器、包及匿名块以独占一行的 / 结束。
func Split(source string) []string {
	segments := Segments(source)
	result := make([]string, len(segments))
	for i, s := range segments {
		result[i] = s.SQL
	}
	return result
}

func Segments(source string) []Statement {
	if strings.TrimSpace(source) == "" {
		return nil
	}
	src := utf16.Encode([]rune(source))
	var result []Statement
	st := normal
	segmentStart := 0
	procedural := false
	i := 0
	for i < len(src) {
		if st == normal && procedural && isLineStart(src, i) {
			lineEnd := indexOf(src, '\n', i)
			if lineEnd < 0 {
				lineEnd = len(src)
			}
			line := strings.TrimSpace(strings.ReplaceAll(decode(src[i:lineEnd]), "\r", ""))
			if line == "/" {
				result = addSegment(result, src, segmentStart, i)
				if lineEnd < len(src) {
					i = lineEnd + 1
				} else {
					i = lineEnd
				}
				segmentStart = i
				procedural = false
				continue
			}
		}
		current := src[i]
		var next uint16
		if i+1 < len(src) {
			next = src[i+1]
		}
		switch st {
		case normal:
			if current == '-' && next == '-' {
				st = lineComment
				i += 2
				continue
			}
			if current == '/' && next == '*' {
				st = blockComment
				i += 2
				continue
			}
			switch current {
			case '\'':
				st = singleQuote
			case '"':
				st = doubleQuote
			case ';':
				procedural = procedural || isProcedural(decode(src[segmentStart:i]))
				if !procedural {
					result = addSegment(result, src, segmentStart, i)
					segmentStart = i + 1
				}
			}
		case singleQuote:
			if current == '\'' && next == '\'' {
				i += 2
				continue
			}
			if current == '\'' {
				st = normal
			}
		case doubleQuote:
			if current == '"' && next == '"' {
				i += 2
				continue
			}
			if current == '"' {
				st = normal
			}
		case lineComment:
			if current == '\n' {
				st = normal
			}
		case blockComment:
			if current == '*' && next == '/' {
				st = normal
				i += 2
				continue
			}
		}
		i++
	}
	return addSegment(result, src, segmentStart, len(src))
}

// CurrentStatement 返回光标所在语句；光标落在语句之间时取前一条，都没有则取第一条。
func CurrentStatement(source string, caret int) (Statement, bool) {
	statements := Segments(source)
	if len(statements) == 0 {
		return Statement{}, false
	}
	length := len(utf16.Encode([]rune(source)))
	if caret < 0 {
		caret = 0
	}
	if caret > length {
		caret = length
	}
	for _, s := range statements {
		if caret >= s.Start && caret <= s.End {
			return s, true
		}
	}
	var before *Statement
	for i := range statements {
		if statements[i].End < caret {
			before = &statements[i]
		}
	}
	if before != nil {
		return *before, true
	}
	return statements[0], true
}

// StripLeadingComments 去掉语句开头的空白和注释。
func StripLeadingComments(sql string) string {
	remaining := sql
	for {
		remaining = strings.TrimLeftFunc(remaining, unicode.IsSpace)
		switch {
		case strings.HasPrefix(remaining, "--"):
			newline := strings.IndexByte(remaining, '\n')
			if newline < 0 {
				return ""
			}
			remaining = remaining[newline+1:]
		case strings.HasPrefix(remaining, "/*"):
			end := strings.Index(remaining[2:], "*/")
			if end < 0 {
				return ""
			}
			remaining = remaining[end+4:]
		default:
			return remaining
		}
	}
}

func isProcedural(sql string) bool {
	return proceduralPrefix.MatchString(StripLeadingComments(sql))
}

func isLineStart(src []uint16, i int) bool { return i == 0 || src[i-1] == '\n' }

func indexOf(src []uint16, value uint16, from int) int {
	for i := from; i < len(src); i++ {
		if src[i] == value {
			return i
		}
	}
	return -1
}

func decode(units []uint16) string { return string(utf16.Decode(units)) }

func isSpace(unit uint16) bool { return unit < 0x80 && unicode.IsSpace(rune(unit)) || unit == 0x3000 }

func addSegment(result []Statement, src []uint16, start, end int) []Statement {
	for start < end && isSpace(src[start]) {
		start++
	}
	for end > start && isSpace(src[end-1]) {
		end--
	}
	if start >= end {
		return result
	}
	text := decode(src[start:end])
	if strings.TrimSpace(StripLeadingComments(text)) == "" {
		return result
	}
	return append(result, Statement{SQL: text, Start: start, End: end})
}
