package install

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

var ErrInvalidJSON = errors.New("JSON 格式无效或顶层不是对象")

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

type jsonMember struct {
	key         string
	keyStart    int
	keyEnd      int
	colonPos    int
	valStart    int
	valEnd      int
	commaBefore int // -1 表示首个成员
	commaAfter  int // -1 表示末个成员
}

type jsonObjectSpan struct {
	openBrace  int
	closeBrace int
	members    []jsonMember
}

// parseJSONObject 严格校验并扫描 [start, end) 内的 JSON 对象，返回各直接成员的精确字节偏移。
func parseJSONObject(src []byte, start, end int) (jsonObjectSpan, error) {
	i := skipWS(src, start, end)
	if i >= end || src[i] != '{' {
		return jsonObjectSpan{}, ErrInvalidJSON
	}
	openPos := i
	i = skipWS(src, i+1, end)
	span := jsonObjectSpan{openBrace: openPos}
	if i >= end {
		return jsonObjectSpan{}, ErrInvalidJSON
	}
	if src[i] == '}' {
		span.closeBrace = i
		return span, nil
	}

	prevComma := -1
	for {
		if i >= end || src[i] != '"' {
			return jsonObjectSpan{}, ErrInvalidJSON
		}
		keyStart := i
		keyEnd, err := scanJSONString(src, i, end)
		if err != nil {
			return jsonObjectSpan{}, err
		}
		var key string
		if err := json.Unmarshal(src[keyStart:keyEnd], &key); err != nil {
			return jsonObjectSpan{}, ErrInvalidJSON
		}

		i = skipWS(src, keyEnd, end)
		if i >= end || src[i] != ':' {
			return jsonObjectSpan{}, ErrInvalidJSON
		}
		colonPos := i
		valStart := skipWS(src, colonPos+1, end)
		valEnd, err := scanJSONValue(src, valStart, end)
		if err != nil {
			return jsonObjectSpan{}, err
		}

		m := jsonMember{
			key:         key,
			keyStart:    keyStart,
			keyEnd:      keyEnd,
			colonPos:    colonPos,
			valStart:    valStart,
			valEnd:      valEnd,
			commaBefore: prevComma,
			commaAfter:  -1,
		}

		i = skipWS(src, valEnd, end)
		if i >= end {
			return jsonObjectSpan{}, ErrInvalidJSON
		}
		if src[i] == ',' {
			m.commaAfter = i
			prevComma = i
			span.members = append(span.members, m)
			i = skipWS(src, i+1, end)
			continue
		}
		if src[i] == '}' {
			span.members = append(span.members, m)
			span.closeBrace = i
			return span, nil
		}
		return jsonObjectSpan{}, ErrInvalidJSON
	}
}

func findMember(span jsonObjectSpan, key string) (jsonMember, bool) {
	for _, m := range span.members {
		if m.key == key {
			return m, true
		}
	}
	return jsonMember{}, false
}

// GetJSONMemberRaw 提取指定路径（如 ["statusLine"] 或 ["sidecars","tokshare/quota"]）对应的原始值字节切片。
func GetJSONMemberRaw(src []byte, path []string) (raw []byte, found bool, err error) {
	body, _ := stripBOM(src)
	if !json.Valid(body) {
		return nil, false, ErrInvalidJSON
	}
	start, end := 0, len(body)
	for depth, key := range path {
		span, err := parseJSONObject(body, start, end)
		if err != nil {
			return nil, false, err
		}
		m, ok := findMember(span, key)
		if !ok {
			return nil, false, nil
		}
		if depth == len(path)-1 {
			return append([]byte(nil), body[m.valStart:m.valEnd]...), true, nil
		}
		start, end = m.valStart, m.valEnd
	}
	return nil, false, nil
}

// SetJSONMemberRaw 仅修改 JSON 对象中指定路径对应成员的值，保持文件其余字节（BOM、键序、缩进、换行、未转义 <>&）完全不变。
// newVal 是待写入成员的值（支持任意 Go 值，或 json.RawMessage 原样字节）；不转义 <>&。
func SetJSONMember(src []byte, path []string, newVal any) ([]byte, error) {
	if len(path) == 0 {
		return nil, errors.New("空 JSON 路径")
	}
	body, hasBOM := stripBOM(src)
	if !json.Valid(body) {
		return nil, ErrInvalidJSON
	}
	eol := detectEOL(body)
	stepIndent := detectIndentStep(body)

	// 定位最深已存在对象层级。
	start, end := 0, len(body)
	var parentSpans []jsonObjectSpan
	for depth := 0; depth < len(path); depth++ {
		span, err := parseJSONObject(body, start, end)
		if err != nil {
			return nil, err
		}
		parentSpans = append(parentSpans, span)
		m, ok := findMember(span, path[depth])
		if !ok {
			// 需要在此层级插入剩余嵌套路径。
			valToInsert := newVal
			for k := len(path) - 1; k > depth; k-- {
				valToInsert = map[string]any{path[k]: valToInsert}
			}
			outBody, err := insertMember(body, span, path[depth], valToInsert, stepIndent, eol)
			if err != nil {
				return nil, err
			}
			return reattachBOM(outBody, hasBOM), nil
		}
		if depth == len(path)-1 {
			// 目标键已存在：仅替换 [m.valStart:m.valEnd] 区间！
			memberIndent := lineIndentAt(body, m.keyStart)
			valBytes, err := formatValueForContext(newVal, memberIndent, stepIndent, eol, isMultilineObject(body, span))
			if err != nil {
				return nil, err
			}
			outBody := make([]byte, 0, len(body)-(m.valEnd-m.valStart)+len(valBytes))
			outBody = append(outBody, body[:m.valStart]...)
			outBody = append(outBody, valBytes...)
			outBody = append(outBody, body[m.valEnd:]...)
			if !json.Valid(outBody) {
				return nil, errors.New("内部错误：替换结果不是有效 JSON")
			}
			return reattachBOM(outBody, hasBOM), nil
		}
		start, end = m.valStart, m.valEnd
	}
	_ = parentSpans
	return nil, ErrInvalidJSON
}

// DeleteJSONMember 仅删除 JSON 对象中指定路径的成员，保持文件其余字节完全不变。
// 若 cleanEmptyParents 为 true，且删除后父对象变空，则一并删除父成员（例如清理我们新建的空 "sidecars" 对象）。
func DeleteJSONMember(src []byte, path []string, cleanEmptyParents bool) ([]byte, error) {
	if len(path) == 0 {
		return nil, errors.New("空 JSON 路径")
	}
	body, hasBOM := stripBOM(src)
	if !json.Valid(body) {
		return nil, ErrInvalidJSON
	}

	type frame struct {
		span   jsonObjectSpan
		member jsonMember
	}
	var stack []frame
	start, end := 0, len(body)
	for _, key := range path {
		span, err := parseJSONObject(body, start, end)
		if err != nil {
			return nil, err
		}
		m, ok := findMember(span, key)
		if !ok {
			return append([]byte(nil), src...), nil
		}
		stack = append(stack, frame{span: span, member: m})
		start, end = m.valStart, m.valEnd
	}

	// 从最深层开始删除；若要求清理空父对象且删除后只剩 0 个成员，则向上提升删除目标。
	delIdx := len(stack) - 1
	for cleanEmptyParents && delIdx > 0 && len(stack[delIdx].span.members) == 1 {
		delIdx--
	}

	f := stack[delIdx]
	outBody, err := deleteMemberFromObject(body, f.span, f.member)
	if err != nil {
		return nil, err
	}
	if !json.Valid(outBody) {
		return nil, errors.New("内部错误：删除结果不是有效 JSON")
	}
	return reattachBOM(outBody, hasBOM), nil
}

func insertMember(body []byte, span jsonObjectSpan, key string, val any, stepIndent, eol string) ([]byte, error) {
	keyJSON, err := marshalNoEscapeHTML(key, "", "", eol)
	if err != nil {
		return nil, err
	}

	if len(span.members) == 0 {
		// 空对象 {} 或 {\n}
		parentIndent := lineIndentAt(body, span.openBrace)
		childIndent := parentIndent + stepIndent
		valBytes, err := formatValueForContext(val, childIndent, stepIndent, eol, true)
		if err != nil {
			return nil, err
		}
		var ins bytes.Buffer
		ins.WriteString(eol)
		ins.WriteString(childIndent)
		ins.Write(keyJSON)
		ins.WriteString(": ")
		ins.Write(valBytes)
		ins.WriteString(eol)
		ins.WriteString(parentIndent)

		out := make([]byte, 0, len(body)+ins.Len())
		out = append(out, body[:span.openBrace+1]...)
		out = append(out, ins.Bytes()...)
		out = append(out, body[span.closeBrace:]...)
		if !json.Valid(out) {
			return nil, errors.New("内部错误：空对象插入结果不是有效 JSON")
		}
		return out, nil
	}

	last := span.members[len(span.members)-1]
	multiline := isMultilineObject(body, span)
	var ins bytes.Buffer
	if multiline {
		memberIndent := lineIndentAt(body, last.keyStart)
		valBytes, err := formatValueForContext(val, memberIndent, stepIndent, eol, true)
		if err != nil {
			return nil, err
		}
		ins.WriteByte(',')
		ins.WriteString(eol)
		ins.WriteString(memberIndent)
		ins.Write(keyJSON)
		ins.WriteString(": ")
		ins.Write(valBytes)
	} else {
		valBytes, err := formatValueForContext(val, "", "", eol, false)
		if err != nil {
			return nil, err
		}
		ins.WriteString(", ")
		ins.Write(keyJSON)
		ins.WriteString(": ")
		ins.Write(valBytes)
	}

	out := make([]byte, 0, len(body)+ins.Len())
	out = append(out, body[:last.valEnd]...)
	out = append(out, ins.Bytes()...)
	out = append(out, body[last.valEnd:]...)
	if !json.Valid(out) {
		return nil, errors.New("内部错误：插入结果不是有效 JSON")
	}
	return out, nil
}

func deleteMemberFromObject(body []byte, span jsonObjectSpan, m jsonMember) ([]byte, error) {
	if len(span.members) == 1 {
		// 唯一成员：还原为 {}，保留外围空白与换行。
		out := make([]byte, 0, len(body))
		out = append(out, body[:span.openBrace+1]...)
		out = append(out, body[span.closeBrace:]...)
		return out, nil
	}

	if m.commaAfter >= 0 {
		// 不是最后一个成员：删掉本成员（含前导行缩进）直到其后的逗号与紧随空白/单个换行。
		delStart := lineStartAfterPrevToken(body, span.openBrace, m.commaBefore, m.keyStart)
		delEnd := m.commaAfter + 1
		// 吞掉逗号后的水平空白及紧随的一个换行（如果是多行格式）
		for delEnd < len(body) && (body[delEnd] == ' ' || body[delEnd] == '\t') {
			delEnd++
		}
		if delEnd < len(body) && body[delEnd] == '\r' {
			delEnd++
		}
		if delEnd < len(body) && body[delEnd] == '\n' {
			delEnd++
		}
		out := make([]byte, 0, len(body)-(delEnd-delStart))
		out = append(out, body[:delStart]...)
		out = append(out, body[delEnd:]...)
		return out, nil
	}

	// 最后一个成员（且前面有成员）：直接从前一个逗号删到本成员 valEnd，前成员后的闭合换行与 `}` 完整保留。
	out := make([]byte, 0, len(body)-(m.valEnd-m.commaBefore))
	out = append(out, body[:m.commaBefore]...)
	out = append(out, body[m.valEnd:]...)
	return out, nil
}

func lineStartAfterPrevToken(body []byte, openBrace, commaBefore, keyStart int) int {
	limit := openBrace + 1
	if commaBefore >= 0 {
		limit = commaBefore + 1
	}
	// 从 keyStart 向前回退水平空白；若紧贴换行，则停在换行后，仅删除当前整行。
	p := keyStart
	for p > limit && (body[p-1] == ' ' || body[p-1] == '\t') {
		p--
	}
	return p
}

func formatValueForContext(val any, baseIndent, stepIndent, eol string, multiline bool) ([]byte, error) {
	if raw, ok := val.(json.RawMessage); ok {
		if !json.Valid(raw) {
			return nil, ErrInvalidJSON
		}
		return append([]byte(nil), raw...), nil
	}
	if !multiline {
		return marshalNoEscapeHTML(val, "", "", eol)
	}
	return marshalNoEscapeHTML(val, baseIndent, stepIndent, eol)
}

func marshalNoEscapeHTML(v any, prefix, indent, eol string) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if indent != "" || prefix != "" {
		enc.SetIndent(prefix, indent)
	}
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	out := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	if eol == "\r\n" {
		out = bytes.ReplaceAll(out, []byte("\n"), []byte("\r\n"))
	}
	return out, nil
}

func stripBOM(src []byte) ([]byte, bool) {
	if bytes.HasPrefix(src, utf8BOM) {
		return src[len(utf8BOM):], true
	}
	return src, false
}

func reattachBOM(body []byte, hasBOM bool) []byte {
	if !hasBOM {
		return body
	}
	out := make([]byte, 0, len(utf8BOM)+len(body))
	out = append(out, utf8BOM...)
	out = append(out, body...)
	return out
}

func detectEOL(b []byte) string {
	if bytes.Contains(b, []byte("\r\n")) {
		return "\r\n"
	}
	return "\n"
}

func detectIndentStep(b []byte) string {
	// 扫描第一个带缩进的非空行，识别 \t 或空格宽度。
	lines := strings.Split(string(bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))), "\n")
	for _, ln := range lines {
		if len(ln) == 0 {
			continue
		}
		if ln[0] == '\t' {
			return "\t"
		}
		if ln[0] == ' ' {
			n := 0
			for n < len(ln) && ln[n] == ' ' {
				n++
			}
			if n < len(ln) && n > 0 {
				return strings.Repeat(" ", n)
			}
		}
	}
	return "  "
}

func lineIndentAt(b []byte, pos int) string {
	lineStart := pos
	for lineStart > 0 && b[lineStart-1] != '\n' {
		lineStart--
	}
	end := lineStart
	for end < pos && (b[end] == ' ' || b[end] == '\t') {
		end++
	}
	return string(b[lineStart:end])
}

func isMultilineObject(b []byte, span jsonObjectSpan) bool {
	return bytes.IndexByte(b[span.openBrace:span.closeBrace], '\n') >= 0
}

func skipWS(b []byte, i, end int) int {
	for i < end {
		switch b[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

func scanJSONString(b []byte, i, end int) (int, error) {
	if i >= end || b[i] != '"' {
		return 0, ErrInvalidJSON
	}
	i++
	for i < end {
		c := b[i]
		if c == '\\' {
			i += 2
			if i > end {
				return 0, ErrInvalidJSON
			}
			continue
		}
		if c == '"' {
			return i + 1, nil
		}
		i++
	}
	return 0, ErrInvalidJSON
}

func scanJSONValue(b []byte, i, end int) (int, error) {
	if i >= end {
		return 0, ErrInvalidJSON
	}
	switch b[i] {
	case '"':
		return scanJSONString(b, i, end)
	case '{', '[':
		depth := 0
		for i < end {
			switch b[i] {
			case '"':
				var err error
				i, err = scanJSONString(b, i, end)
				if err != nil {
					return 0, err
				}
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1, nil
				}
			}
			i++
		}
		return 0, ErrInvalidJSON
	default:
		// number, true, false, null
		start := i
		for i < end {
			switch b[i] {
			case ' ', '\t', '\r', '\n', ',', '}', ']':
				if i == start {
					return 0, ErrInvalidJSON
				}
				return i, nil
			}
			i++
		}
		if i == start {
			return 0, ErrInvalidJSON
		}
		return i, nil
	}
}
