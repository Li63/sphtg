package selfmedia

import (
	"regexp"
	"strings"
)

var tableDelimiterCellPattern = regexp.MustCompile(`^:?-{3,}:?$`)

type markdownTable struct {
	headers [][]byte
	rows    [][][]byte
	next    int
}

// prepareTablesForPlatform 按平台策略准备一次发布使用的临时正文。
// native 与 passthrough 模式逐字返回原文；readable 模式只替换有效 GFM 表格，文章存储不会被回写。
func prepareTablesForPlatform(content string, mode TableMode) (string, int) {
	if mode == TableModeNative || mode == TableModePassthrough {
		return content, countMarkdownTables(content)
	}
	return convertMarkdownTablesToReadable(content)
}

// convertMarkdownTablesToReadable 把 GFM 表格转换成所有富文本/纯文本编辑器都能读的列表。
// 没有有效表格时逐字返回输入，避免普通文章发生无意义变化。
func convertMarkdownTablesToReadable(content string) (string, int) {
	newline := "\n"
	if strings.Contains(content, "\r\n") {
		newline = "\r\n"
	}
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	var out []string
	tableCount := 0
	inFence := byte(0)
	fenceLen := 0

	for i := 0; i < len(lines); {
		if marker, length, ok := markdownFence(lines[i]); ok {
			out = append(out, lines[i])
			if inFence == 0 {
				inFence, fenceLen = marker, length
			} else if marker == inFence && length >= fenceLen && closesMarkdownFence(lines[i], length) {
				inFence, fenceLen = 0, 0
			}
			i++
			continue
		}
		if inFence == 0 {
			if table, ok := parseMarkdownTable(lines, i); ok {
				out = append(out, readableTableLines(table)...)
				tableCount++
				i = table.next
				continue
			}
		}
		out = append(out, lines[i])
		i++
	}

	if tableCount == 0 {
		return content, 0
	}
	return strings.Join(out, newline), tableCount
}

func countMarkdownTables(content string) int {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	count := 0
	inFence := byte(0)
	fenceLen := 0
	for i := 0; i < len(lines); {
		if marker, length, ok := markdownFence(lines[i]); ok {
			if inFence == 0 {
				inFence, fenceLen = marker, length
			} else if marker == inFence && length >= fenceLen && closesMarkdownFence(lines[i], length) {
				inFence, fenceLen = 0, 0
			}
			i++
			continue
		}
		if inFence == 0 {
			if table, ok := parseMarkdownTable(lines, i); ok {
				count++
				i = table.next
				continue
			}
		}
		i++
	}
	return count
}

func parseMarkdownTable(lines []string, start int) (markdownTable, bool) {
	if start+1 >= len(lines) || leadingIndent(lines[start]) >= 4 || leadingIndent(lines[start+1]) >= 4 {
		return markdownTable{}, false
	}
	headers, headerHasPipe := splitMarkdownTableRow(lines[start])
	delimiters, delimiterHasPipe := splitMarkdownTableRow(lines[start+1])
	if !headerHasPipe || !delimiterHasPipe || len(headers) == 0 || len(headers) != len(delimiters) {
		return markdownTable{}, false
	}
	for _, cell := range delimiters {
		if !tableDelimiterCellPattern.MatchString(strings.ReplaceAll(strings.TrimSpace(string(cell)), " ", "")) {
			return markdownTable{}, false
		}
	}

	table := markdownTable{headers: headers, next: start + 2}
	for table.next < len(lines) {
		line := lines[table.next]
		if strings.TrimSpace(line) == "" || leadingIndent(line) >= 4 {
			break
		}
		cells, hasPipe := splitMarkdownTableRow(line)
		if !hasPipe {
			break
		}
		table.rows = append(table.rows, cells)
		table.next++
	}
	return table, true
}

func readableTableLines(table markdownTable) []string {
	if len(table.rows) == 0 {
		lines := []string{"**表格字段**"}
		for i, header := range table.headers {
			lines = append(lines, "- "+columnName(header, i)+"：—")
		}
		return lines
	}

	var out []string
	for rowIndex, row := range table.rows {
		if rowIndex > 0 {
			out = append(out, "")
		}
		firstValue := cellValue(row, 0)
		out = append(out, "**"+columnName(table.headers[0], 0)+"："+firstValue+"**")
		columnCount := len(table.headers)
		if len(row) > columnCount {
			columnCount = len(row)
		}
		for column := 1; column < columnCount; column++ {
			var header []byte
			if column < len(table.headers) {
				header = table.headers[column]
			}
			out = append(out, "- "+columnName(header, column)+"："+cellValue(row, column))
		}
	}
	return out
}

func columnName(cell []byte, index int) string {
	if value := strings.TrimSpace(string(cell)); value != "" {
		return value
	}
	return "第" + decimal(index+1) + "列"
}

func cellValue(row [][]byte, index int) string {
	if index < len(row) {
		if value := strings.TrimSpace(string(row[index])); value != "" {
			return value
		}
	}
	return "—"
}

func decimal(n int) string {
	if n == 0 {
		return "0"
	}
	var digits [20]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
}

func leadingIndent(line string) int {
	count := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			count++
		case '\t':
			count += 4
		default:
			return count
		}
	}
	return count
}

func markdownFence(line string) (marker byte, length int, ok bool) {
	trimmed := strings.TrimLeft(line, " \t")
	if leadingIndent(line) > 3 || len(trimmed) < 3 || (trimmed[0] != '`' && trimmed[0] != '~') {
		return 0, 0, false
	}
	marker = trimmed[0]
	for length < len(trimmed) && trimmed[length] == marker {
		length++
	}
	return marker, length, length >= 3
}

func closesMarkdownFence(line string, markerLength int) bool {
	trimmed := strings.TrimLeft(line, " \t")
	return markerLength <= len(trimmed) && strings.TrimSpace(trimmed[markerLength:]) == ""
}

// splitMarkdownTableRow 按未转义、且不在行内代码中的管道符切单元格。
// 返回的单元格保留其它 Markdown，只把 \| 还原成文字管道符。
func splitMarkdownTableRow(line string) ([][]byte, bool) {
	trimmed := strings.TrimSpace(line)
	var cells [][]byte
	var cell []byte
	hasPipe := false
	codeTicks := 0
	for i := 0; i < len(trimmed); {
		switch trimmed[i] {
		case '\\':
			if i+1 < len(trimmed) && trimmed[i+1] == '|' {
				cell = append(cell, '|')
				i += 2
				continue
			}
			cell = append(cell, trimmed[i])
			i++
		case '`':
			run := 1
			for i+run < len(trimmed) && trimmed[i+run] == '`' {
				run++
			}
			cell = append(cell, trimmed[i:i+run]...)
			if codeTicks == 0 {
				codeTicks = run
			} else if codeTicks == run {
				codeTicks = 0
			}
			i += run
		case '|':
			if codeTicks > 0 {
				cell = append(cell, '|')
				i++
				continue
			}
			hasPipe = true
			cells = append(cells, []byte(strings.TrimSpace(string(cell))))
			cell = nil
			i++
		default:
			cell = append(cell, trimmed[i])
			i++
		}
	}
	cells = append(cells, []byte(strings.TrimSpace(string(cell))))
	if len(cells) > 0 && len(cells[0]) == 0 {
		cells = cells[1:]
	}
	if len(cells) > 0 && len(cells[len(cells)-1]) == 0 {
		cells = cells[:len(cells)-1]
	}
	return cells, hasPipe
}
