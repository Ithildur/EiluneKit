package decoder

import (
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"math"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/Ithildur/EiluneKit/internal/jsonmodel"
)

type jsonScan struct {
	buf       bytes.Buffer
	dec       jsontext.Decoder
	bounds    jsonBounds
	request   *http.Request
	unread    []byte
	readErr   error
	violation error
	offset    int
}

var scans = sync.Pool{New: func() any { return new(jsonScan) }}

// Each additional body read must be requested by the decoder. A syntax-only
// probe cannot tell whether a field name or value already failed binding.
// 后续读取只能由解码器发起。仅检查语法无法判断字段名或值是否已导致绑定失败。
func (s *jsonScan) Read(p []byte) (int, error) {
	if len(s.unread) == 0 && s.readErr == nil && s.violation == nil {
		s.fill()
	}
	if s.violation != nil {
		return 0, s.violation
	}
	n := copy(p, s.unread)
	s.unread = s.unread[n:]
	if len(s.unread) != 0 {
		return n, nil
	}
	return n, s.readErr
}

func (s *jsonScan) fill() {
	start := s.buf.Len()
	size := 4 << 10
	if remaining := s.request.ContentLength - int64(start); remaining > 0 {
		if start >= size/2 {
			size = 32 << 10
		}
		size = int(min(int64(size), remaining))
	}
	s.buf.Grow(size)
	p := s.buf.AvailableBuffer()[:size]
	n, err := s.request.Body.Read(p)
	s.buf.Write(p[:n])
	s.unread, s.readErr = s.buf.Bytes()[start:], err
	s.offset, s.violation = s.bounds.check(s.buf.Bytes())
	field, ok := s.violation.(*json.SemanticError)
	if !ok || s.bounds.RejectNull && errors.Is(field, ErrNull) {
		return
	}
	// Global limits reject the chunk immediately. For field rules let binding
	// report earlier errors in this object, stopping at the offending token.
	// 全局限制立即拒绝当前块。字段校验先让绑定报告对象内更早的错误，最多读到违规 token。
	s.unread = s.unread[:s.offset+1-start]
	if s.readErr == nil || s.readErr == io.EOF {
		s.readErr = field
	}
	s.violation = nil
}

func (o JSONOptions) decodeChecked(r *http.Request, out any, opts []json.Options) error {
	s := scans.Get().(*jsonScan)
	s.request = r
	s.bounds = jsonBounds{
		JSONOptions: o, stack: s.bounds.stack[:0],
		fields: s.bounds.fields[:0], seen: s.bounds.seen[:0],
	}
	err := s.decode(out, opts)
	// Do not retain a request, large body or unusually deep stack in the pool.
	// 池中不保留请求、大请求体或过深的栈。
	if s.buf.Cap() <= 64<<10 && cap(s.bounds.stack) <= 128 && cap(s.bounds.seen) <= 64<<10 {
		s.request, s.readErr, s.unread, s.violation = nil, nil, nil, nil
		s.dec.Reset(http.NoBody)
		s.buf.Reset()
		scans.Put(s)
	}
	return err
}

func (s *jsonScan) decode(out any, opts []json.Options) error {
	dst := reflect.ValueOf(out)
	// Only a zero destination without application callbacks can be rolled back.
	// 只有不触发应用回调的零值目标才能回滚。
	stream := false
	if dst.Kind() == reflect.Pointer && !dst.IsNil() {
		input := jsonmodel.InputFor(dst.Type().Elem())
		stream = !input.Custom && dst.Elem().IsZero()
		if s.bounds.ValidateFields {
			s.bounds.fields = append(s.bounds.fields, fieldScope{next: input.Root})
		}
	}
	s.fill()
	var err error
	switch {
	case s.violation != nil:
		return s.confirm(s.violation, s.offset)
	case !stream:
		// Check the entire input before calling user code or modifying existing data.
		// 调用用户代码或修改已有数据前，先检查完整输入。
		err = s.syntax(s, math.MaxInt64)
		if err == nil {
			return json.Unmarshal(s.buf.Bytes(), out, opts...)
		}
	case s.readErr == io.EOF:
		err = json.Unmarshal(s.buf.Bytes(), out, opts...)
	default:
		err = json.UnmarshalRead(s, out, opts...)
	}
	if err == nil {
		return nil
	}
	if stream {
		dst.Elem().SetZero()
	}
	if s.violation != nil {
		return s.confirm(s.violation, s.offset)
	}
	if field, ok := s.readErr.(*json.SemanticError); ok {
		if errors.Is(err, field) {
			return field
		}
		return err
	}
	if _, ok := errors.AsType[*json.SemanticError](err); ok {
		return s.confirm(err, s.buf.Len())
	}
	return err
}

// Only errors already on hand may supersede a rejection. Never fetch the
// rest of a failed request to decide which error to report.
// 只有已收到的错误可优先于当前错误。请求已被拒绝时，不再读取剩余正文来决定错误原因。
func (s *jsonScan) confirm(cause error, offset int) error {
	if s.readErr == io.EOF && offset >= s.buf.Len()/2 && jsontext.Value(s.buf.Bytes()).IsValid() {
		return cause
	}
	err := s.syntax(&s.buf, int64(offset))
	if err != nil && (s.readErr == io.EOF || !errors.Is(err, io.ErrUnexpectedEOF)) {
		return err
	}
	// A reader can return a body limit alongside a syntactically complete prefix.
	// 读取器可能在返回语法完整的前缀时同时报告正文超限。
	if s.readErr != io.EOF && (s.violation == nil || err != nil) {
		return cmp.Or(s.readErr, cause)
	}
	return cause
}

// Validate through the offending token so earlier syntax and duplicate-name
// errors take precedence. The offset is zero-based, InputOffset is exclusive.
// 校验至违规 token，保留更早的语法和重名错误。offset 从零开始，InputOffset 指向 token 之后。
func (s *jsonScan) syntax(r io.Reader, offset int64) error {
	s.dec.Reset(r)
	for s.dec.InputOffset() <= offset {
		second := s.dec.StackDepth() == 0 && s.dec.InputOffset() != 0
		_, err := s.dec.ReadToken()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if second {
			return &jsontext.SyntacticError{ByteOffset: s.dec.InputOffset(), Err: errors.New("multiple JSON values")}
		}
	}
	return nil
}

type jsonContainer struct {
	object bool
	commas int
}

type fieldScope struct {
	model, next      *jsonmodel.Value
	keyStart, keyEnd int
}

type jsonBounds struct {
	JSONOptions
	stack               []jsonContainer
	fields              []fieldScope
	seen                []bool
	key, quoted         bool
	next, start, length int
}

// Only scan new bytes. The standard decoder checks the syntax, so a comma
// in a valid container always adds one member.
// 只扫描新增字节。标准库检查语法，合法容器内每个逗号都对应一个新增成员。
func (b *jsonBounds) check(data []byte) (int, error) {
	for i := b.next; i < len(data); {
		if b.quoted {
			var closed bool
			i, closed = b.scanString(data, i)
			if b.key {
				if b.MaxKeyLength > 0 && b.length > b.MaxKeyLength {
					return i - 1, ErrMaxKeyLength
				}
			} else if b.MaxStringLength > 0 && b.length > b.MaxStringLength {
				return i - 1, ErrMaxStringLength
			}
			if !closed {
				b.next = i
				return 0, nil
			}
			if b.key && len(b.fields) > 0 {
				if err := b.field(data, i); err != nil {
					return i - 1, err
				}
			}
			b.quoted, b.key = false, false
			continue
		}
		switch data[i] {
		case '"':
			b.quoted = true
			b.start = i
			b.length = 0
		case 'l':
			// A prefix ending in 'n' may still be an incomplete literal.
			// 以 n 结尾的前缀尚不足以判定 null。
			if i >= 3 && string(data[i-3:i+1]) == "null" {
				if err := b.checkNull(data, i-3); err != nil {
					return i, err
				}
			}
		case '{', '[':
			if b.key {
				return i, ErrInvalidJSON
			}
			if b.MaxDepth > 0 && len(b.stack) >= b.MaxDepth {
				return i, ErrMaxDepth
			}
			b.key = data[i] == '{'
			b.stack = append(b.stack, jsonContainer{object: b.key})
			if len(b.fields) > 0 {
				b.pushScope(data[i])
			}
		case '}', ']':
			if len(b.stack) == 0 {
				return i, ErrInvalidJSON
			}
			b.stack = b.stack[:len(b.stack)-1]
			b.key = false
			if len(b.fields) > 0 {
				if err := b.popScope(data, i); err != nil {
					return i, err
				}
			}
		case ',':
			if len(b.stack) == 0 {
				return i, ErrInvalidJSON
			}
			parent := &b.stack[len(b.stack)-1]
			parent.commas++
			if b.MaxCollection > 0 && parent.commas >= b.MaxCollection {
				return i, ErrMaxCollection
			}
			b.key = parent.object
		}
		i++
	}
	b.next = len(data)
	return 0, nil
}

// The outermost scope describes the destination. Each open container
// has one more scope only when field validation is enabled.
// 最外层记录解码目标。仅开启字段校验时，每个未闭合容器再占一层。
func (b *jsonBounds) scope() *fieldScope {
	return &b.fields[len(b.fields)-1]
}

func (b *jsonBounds) pushScope(kind byte) {
	var c fieldScope
	if m := b.scope().next; m != nil && m.Kind == kind {
		c.model, c.next = m, m.Elem
		// Required members share one buffer across nested and sibling objects.
		// 嵌套对象和同级对象的必填字段标记复用同一缓冲区。
		b.seen = append(b.seen, make([]bool, len(m.Required))...)
	}
	b.fields = append(b.fields, c)
}

func (b *jsonBounds) popScope(data []byte, offset int) error {
	c := b.scope()
	b.fields = b.fields[:len(b.fields)-1]
	if c.model == nil || len(c.model.Required) == 0 {
		return nil
	}
	start := len(b.seen) - len(c.model.Required)
	missing := slices.Index(b.seen[start:], false)
	b.seen = b.seen[:start]
	if missing < 0 || data[offset] != '}' {
		return nil
	}
	return &json.SemanticError{
		ByteOffset:  int64(offset),
		JSONPointer: b.pointer(data).AppendToken(c.model.Required[missing]),
		Err:         ErrMissingField,
	}
}

func (b *jsonBounds) checkNull(data []byte, offset int) error {
	if len(b.fields) == 0 {
		if b.RejectNull {
			return ErrNull
		}
		return nil
	}
	v := b.scope().next
	if !b.RejectNull && (v == nil || !v.NonNull) {
		return nil
	}
	return &json.SemanticError{
		ByteOffset: int64(offset), JSONPointer: b.pointer(data), JSONKind: 'n', Err: ErrNull,
	}
}

func (b *jsonBounds) field(data []byte, end int) error {
	c := b.scope()
	c.keyStart, c.keyEnd = b.start, end
	if c.model == nil {
		return nil
	}
	name := data[b.start+1 : end-1]
	if len(name) != b.length {
		var buf [64]byte
		var err error
		name, err = jsontext.AppendUnquote(buf[:0], data[b.start:end])
		if err != nil {
			return ErrInvalidJSON
		}
	}
	value, index := c.model.Lookup(name)
	c.next = value
	if index >= 0 {
		seen := b.seen[len(b.seen)-len(c.model.Required):]
		seen[index] = true
	}
	return nil
}

// Build the path only on failure, using the original names and array indices.
// 仅在失败时用原始键名和数组下标构造路径。
func (b *jsonBounds) pointer(data []byte) jsontext.Pointer {
	var path strings.Builder
	for i, c := range b.stack {
		if c.object {
			f := b.fields[i+1]
			key, _ := jsontext.AppendUnquote(nil, data[f.keyStart:f.keyEnd])
			path.WriteString(string(jsontext.Pointer("").AppendToken(string(key))))
		} else {
			path.WriteByte('/')
			path.WriteString(strconv.Itoa(c.commas))
		}
	}
	return jsontext.Pointer(path.String())
}

// Count decoded bytes without materializing a string. Resume incomplete
// escapes at the backslash, even when a client sends one byte per read.
// 不构造字符串，直接统计解码后的字节数。即使每次只读一个字节，未完成的转义也从反斜杠处继续。
func (b *jsonBounds) scanString(data []byte, i int) (int, bool) {
	for i < len(data) {
		start := i
		for i < len(data) && data[i] != '"' && data[i] != '\\' {
			i++
		}
		b.length += i - start
		if i == len(data) {
			break
		}
		if data[i] == '"' {
			return i + 1, true
		}
		if len(data)-i < 2 {
			break
		}
		if data[i+1] != 'u' {
			i += 2
			b.length++
			continue
		}
		if len(data)-i < 6 {
			break
		}
		// The decoder validates the hex digits and pairing. We only need
		// the width, counting two bytes for each half of a surrogate pair.
		// 十六进制数字和配对由解码器校验。这里只计算长度，代理对的每一半计两个字节。
		value, _ := strconv.ParseUint(string(data[i+2:i+6]), 16, 16)
		i += 6
		if utf16.IsSurrogate(rune(value)) {
			b.length += 2
		} else {
			b.length += utf8.RuneLen(rune(value))
		}
	}
	return i, false
}
