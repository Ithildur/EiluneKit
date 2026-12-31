package decoder

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"mime"
	"net/http"
)

var ErrBodyTooLarge = errors.New("body too large")
var ErrInvalidJSON = errors.New("invalid json")

// JSON constraint failures also match [ErrInvalidJSON].
// JSON 约束错误也匹配 [ErrInvalidJSON]。
var (
	// ErrMissingField identifies a missing required member. The enclosing
	// *json.SemanticError provides its full path in JSONPointer.
	// ErrMissingField 表示缺少必填成员。外层 *json.SemanticError 的 JSONPointer 提供完整路径。
	ErrMissingField    = fmt.Errorf("%w: missing required field", ErrInvalidJSON)
	ErrNull            = fmt.Errorf("%w: null is not allowed", ErrInvalidJSON)
	ErrMaxDepth        = fmt.Errorf("%w: maximum nesting depth exceeded", ErrInvalidJSON)
	ErrMaxCollection   = fmt.Errorf("%w: too many array elements or object members", ErrInvalidJSON)
	ErrMaxStringLength = fmt.Errorf("%w: string too long", ErrInvalidJSON)
	ErrMaxKeyLength    = fmt.Errorf("%w: object key too long", ErrInvalidJSON)
)

// JSONDecoder decodes one request body according to opts.
// Typed routes pass a pointer to a body pointer, which must stay nil for JSON null.
// JSONDecoder 按 opts 解码一个请求体。
// 强类型路由传入请求体指针的地址，JSON null 对应的请求体指针必须保持 nil。
type JSONDecoder func(r *http.Request, dst any, opts JSONOptions) error

// IsJSON accepts application/json with optional media type parameters.
// IsJSON 接受可带媒体类型参数的 application/json。
func IsJSON(contentType string) bool {
	if contentType == "application/json" {
		return true
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && mediaType == "application/json"
}

// JSONOptions configures DecodeJSONBodyWithOptions.
// Zero limits are disabled. Lengths count UTF-8 bytes after JSON unescaping.
// JSONOptions 配置 DecodeJSONBodyWithOptions。
// 上限为零时不限制。长度按 JSON 反转义后的 UTF-8 字节数计算。
type JSONOptions struct {
	// DisallowUnknownFields rejects object fields that are not present in the target struct.
	// DisallowUnknownFields 拒绝目标结构体中不存在的对象字段。
	DisallowUnknownFields bool
	// ValidateFields requires fields unless tagged omitempty or omitzero or
	// promoted through an embedded pointer. Non-pointer values reject null
	// except for interfaces and raw JSON.
	// ValidateFields 要求提供未标记 omitempty 或 omitzero 且不经嵌入指针提升的字段。
	// 除接口和原始 JSON 外，非指针值拒绝 null。
	ValidateFields bool
	// RejectNull rejects null anywhere in the document.
	// RejectNull 禁止文档中任何位置出现 null。
	RejectNull bool
	// MaxDepth counts nested objects and arrays, starting at one.
	// MaxDepth 从一开始计算对象和数组的嵌套层数。
	MaxDepth int
	// MaxCollection limits the number of members per object or elements per array.
	// MaxCollection 限制每个对象的成员数或每个数组的元素数。
	MaxCollection   int
	MaxStringLength int
	MaxKeyLength    int
}

// Validate rejects negative JSON limits.
// Validate 拒绝负数上限。
func (o JSONOptions) Validate() error {
	if min(o.MaxDepth, o.MaxCollection, o.MaxStringLength, o.MaxKeyLength) < 0 {
		return errors.New("decoder: JSON limits must not be negative")
	}
	return nil
}

// DecodeJSONBody decodes a JSON request body.
// It sets no size limit. Apply middleware.LimitBody or [http.MaxBytesReader] before decoding.
// It rejects duplicate names and invalid UTF-8 and matches struct fields case-sensitively.
// Call errors.Is(err, ErrBodyTooLarge) or errors.Is(err, ErrInvalidJSON).
// DecodeJSONBody 解码 JSON 请求体。
// 它不限制请求体大小。请在解码前使用 middleware.LimitBody 或 [http.MaxBytesReader] 设置上限。
// 它拒绝重复字段名和无效 UTF-8，并区分大小写匹配结构体字段。
// 调用 errors.Is(err, ErrBodyTooLarge) 或 errors.Is(err, ErrInvalidJSON) 判断错误。
func DecodeJSONBody(r *http.Request, out any) error {
	return DecodeJSONBodyWithOptions(r, out, JSONOptions{})
}

// DecodeJSONBodyWithOptions decodes a JSON request body with options.
// Like [DecodeJSONBody], it sets no size limit.
// It rejects duplicate names and invalid UTF-8 and matches struct fields case-sensitively.
// Call errors.Is(err, ErrBodyTooLarge) or errors.Is(err, ErrInvalidJSON).
// DecodeJSONBodyWithOptions 按选项解码 JSON 请求体。
// 与 [DecodeJSONBody] 一样，它不限制请求体大小。
// 它拒绝重复字段名和无效 UTF-8，并区分大小写匹配结构体字段。
// 调用 errors.Is(err, ErrBodyTooLarge) 或 errors.Is(err, ErrInvalidJSON) 判断错误。
func DecodeJSONBodyWithOptions(r *http.Request, out any, opts JSONOptions) error {
	var jsonOpts []json.Options
	if opts.DisallowUnknownFields {
		jsonOpts = []json.Options{json.RejectUnknownMembers(true)}
	}
	var err error
	if opts.ValidateFields || opts.RejectNull || opts.MaxDepth != 0 || opts.MaxCollection != 0 || opts.MaxStringLength != 0 || opts.MaxKeyLength != 0 {
		if err := opts.Validate(); err != nil {
			return err
		}
		err = opts.decodeChecked(r, out, jsonOpts)
	} else {
		err = json.UnmarshalRead(r.Body, out, jsonOpts...)
	}
	if err == nil || errors.Is(err, ErrInvalidJSON) {
		return err
	}
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return fmt.Errorf("%w: %w", ErrBodyTooLarge, err)
	}
	return fmt.Errorf("%w: %w", ErrInvalidJSON, err)
}
