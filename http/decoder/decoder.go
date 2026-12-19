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
// Zero value preserves DecodeJSONBody behavior.
// JSONOptions 配置 DecodeJSONBodyWithOptions。
// 零值保持 DecodeJSONBody 行为。
type JSONOptions struct {
	// DisallowUnknownFields rejects object fields that are not present in the target struct.
	// DisallowUnknownFields 拒绝目标结构体中不存在的对象字段。
	DisallowUnknownFields bool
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
		jsonOpts = append(jsonOpts, json.RejectUnknownMembers(true))
	}
	if err := json.UnmarshalRead(r.Body, out, jsonOpts...); err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			return fmt.Errorf("%w: %w", ErrBodyTooLarge, err)
		}
		return fmt.Errorf("%w: %w", ErrInvalidJSON, err)
	}
	return nil
}
