package decoder

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
)

func TestJSONLimits(t *testing.T) {
	opts := JSONOptions{MaxDepth: 3, MaxCollection: 2, MaxStringLength: 4, MaxKeyLength: 3, RejectNull: true}
	type input struct {
		Key string `json:"key"`
	}
	for _, tc := range []struct {
		body string
		want error
	}{
		{`{"key":"\ud83d\ude00","中":[{},[]]}`, nil},
		{`{"key":"null","x":{"b":1,"c":2}}`, nil},
		{`{"x":[null]}`, ErrNull},
		{`{"key":"\\","x":null}`, ErrNull},
		{`null`, ErrNull},
		{`{"x":[[{}]]}`, ErrMaxDepth},
		{`{"x":[0,0,[]]}`, ErrMaxCollection},
		{`{"x":[0,0,null]}`, ErrMaxCollection},
		{`{"x":{"a":0,"b":1,"c":2}}`, ErrMaxCollection},
		{`{"key":"\u4e2d12"}`, ErrMaxStringLength},
		{`{"\u4e2da":false}`, ErrMaxKeyLength},
		{`{"key":"x","key":"y"}`, jsontext.ErrDuplicateName},
		{`{"key":"x","key":null}`, jsontext.ErrDuplicateName},
		{`{"x":`, ErrInvalidJSON},
		{`{} {}`, ErrInvalidJSON},
		{``, ErrInvalidJSON},
	} {
		for _, body := range []io.Reader{
			strings.NewReader(tc.body),
			iotest.DataErrReader(strings.NewReader(tc.body)),
			iotest.DataErrReader(strings.NewReader(strings.Repeat(" ", 64) + tc.body)),
			iotest.OneByteReader(strings.NewReader(tc.body)),
		} {
			req := httptest.NewRequest("POST", "/", body)
			err := DecodeJSONBodyWithOptions(req, new(input), opts)
			if !errors.Is(err, tc.want) || err != nil && !errors.Is(err, ErrInvalidJSON) {
				t.Errorf("%T %s: got %v, want %v", body, tc.body, err, tc.want)
			}
		}
	}
	opts.DisallowUnknownFields = true
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"x":1}`))
	if err := DecodeJSONBodyWithOptions(req, new(input), opts); !errors.Is(err, json.ErrUnknownName) {
		t.Fatalf("lost unknown field cause: %v", err)
	}
	req = httptest.NewRequest("POST", "/", iotest.DataErrReader(strings.NewReader(`{"x":1,"x":2}`)))
	if err := DecodeJSONBodyWithOptions(req, new(input), opts); !errors.Is(err, jsontext.ErrDuplicateName) {
		t.Fatalf("unknown field masked duplicate name: %v", err)
	}
	req = httptest.NewRequest("POST", "/", strings.NewReader(`{"key":"abcd"}`))
	req.Body = http.MaxBytesReader(httptest.NewRecorder(), req.Body, 10)
	if err := DecodeJSONBodyWithOptions(req, new(input), opts); !errors.Is(err, ErrBodyTooLarge) || errors.Is(err, ErrInvalidJSON) {
		t.Fatalf("lost body limit: %v", err)
	}
	req = httptest.NewRequest("POST", "/", strings.NewReader(`{"x":1} `))
	req.Body = http.MaxBytesReader(httptest.NewRecorder(), req.Body, 7)
	if err := DecodeJSONBodyWithOptions(req, new(input), opts); !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("unknown field masked a body limit returned in the same read: %v", err)
	}
}

func TestJSONFields(t *testing.T) {
	type row struct {
		Enabled bool `json:"is_enabled,case:ignore"`
		Amount  int  `json:"cost/~"`
	}
	type input struct {
		Count int             `json:"count"`
		Note  *string         `json:"note"`
		Rows  []row           `json:"rows,omitempty"`
		ByKey map[string]*row `json:"byKey,omitempty"`
		Raw   jsontext.Value  `json:"raw,omitzero"`
		Extra *struct {
			Code int `json:"code"`
		} `json:",embed"`
		Details []struct {
			Fields struct {
				Value int `json:"value"`
			} `json:",inline,embed"`
		} `json:"details,inline,omitzero"`
	}
	opts := JSONOptions{ValidateFields: true}
	for _, tc := range []struct {
		body  string
		cause error
		path  jsontext.Pointer
	}{
		{`{"count":0,"note":null,"raw":null,"other":{"rows":[null]}}`, nil, ""},
		{`{"note":"","c\u006funt":0,"rows":[{"IS-ENABLED":false,"cost/~":0}],"byKey":{"k":null}}`, nil, ""},
		{`{}`, ErrMissingField, "/count"},
		{`{"count":0}`, ErrMissingField, "/note"},
		{`{"count":null,"note":null}`, ErrNull, "/count"},
		{`{"count":0,"note":null,"code":null}`, ErrNull, "/code"},
		{`{"details":[{"value":0},{}]}`, ErrMissingField, "/details/1/value"},
		{`{"details":[{"value":null}]}`, ErrNull, "/details/0/value"},
		{`{"count":0,"note":"","rows":null}`, ErrNull, "/rows"},
		{`{"count":0,"note":"","rows":[null]}`, ErrNull, "/rows/0"},
		{`{"rows":[{"is_enabled":false,"cost/~":0},{"is_enabled":true}]}`, ErrMissingField, "/rows/1/cost~1~0"},
		{`{"byKey":{"a\u002fb~c":{"cost/~":0}}}`, ErrMissingField, "/byKey/a~1b~0c/is_enabled"},
		{`{"byKey":{"":{"is_enabled":null}}}`, ErrNull, "/byKey//is_enabled"},
		{`{"count":0,"c\u006funt":1}`, jsontext.ErrDuplicateName, ""},
	} {
		for _, body := range []io.Reader{
			strings.NewReader(tc.body),
			iotest.OneByteReader(strings.NewReader(tc.body)),
			iotest.DataErrReader(strings.NewReader(tc.body)),
		} {
			var got *input
			err := DecodeJSONBodyWithOptions(httptest.NewRequest("POST", "/", body), &got, opts)
			if !errors.Is(err, tc.cause) || (err == nil) != (got != nil) || err != nil && !errors.Is(err, ErrInvalidJSON) {
				t.Fatalf("%T %s: got %+v, error %v, want %v", body, tc.body, got, err, tc.cause)
			}
			if tc.path != "" {
				if sem, ok := errors.AsType[*json.SemanticError](err); !ok || sem.JSONPointer != tc.path {
					t.Fatalf("%T %s: %v, want %q", body, tc.body, err, tc.path)
				}
			}
		}
	}
}

type checkedField struct{}

func (*checkedField) UnmarshalJSON([]byte) error { panic("decoded before checking the whole body") }

func TestCheckedJSONReplay(t *testing.T) {
	opts := JSONOptions{RejectNull: true, MaxCollection: 4, MaxStringLength: 4, MaxKeyLength: 8}
	input := func(parts ...string) *http.Request {
		var readers []io.Reader
		for _, part := range parts {
			readers = append(readers, strings.NewReader(part))
		}
		return httptest.NewRequest("POST", "/", io.MultiReader(readers...))
	}
	var value *map[string]any
	req := input(`{"label":"`, `ok","data"`, `:null,"id"`, `:1}`)
	if err := DecodeJSONBodyWithOptions(req, &value, opts); !errors.Is(err, ErrNull) || value != nil {
		t.Fatalf("lost null across reads: %v, %v", value, err)
	}
	req = input(`{"text":"\u`, `d83d\ud`, `e00","s":"\`, `",]"}`)
	if err := DecodeJSONBodyWithOptions(req, &value, opts); err != nil || (*value)["text"] != "😀" || (*value)["s"] != `",]` {
		t.Fatalf("split escape: %v, %v", value, err)
	}
	// A single escape may span three reads of a batch.
	// 批量请求中的转义序列可能横跨三次读取。
	first := strings.Repeat(" ", 3000) + `{"text":"\ud83d\u`
	last := `e00"}` + strings.Repeat(" ", 16<<10)
	req = input(first, "d", last)
	req.ContentLength = int64(len(first) + 1 + len(last))
	value = nil
	if err := DecodeJSONBodyWithOptions(req, &value, opts); err != nil || (*value)["text"] != "😀" {
		t.Fatalf("split batch escape: %v, %v", value, err)
	}
	req = input(`{"first":{},"later":null}`)
	var custom struct {
		First checkedField `json:"first"`
	}
	if err := DecodeJSONBodyWithOptions(req, &custom, opts); !errors.Is(err, ErrNull) {
		t.Fatalf("custom field: %v", err)
	}
	var required struct {
		First checkedField `json:"first"`
		Last  bool         `json:"last"`
	}
	if err := DecodeJSONBodyWithOptions(input(`{"first":{}}`), &required, JSONOptions{ValidateFields: true}); !errors.Is(err, ErrMissingField) {
		t.Fatalf("missing field before custom decoding: %v", err)
	}
	req = httptest.NewRequest("POST", "/", iotest.TimeoutReader(strings.NewReader(`{"key":1,`)))
	var partial *struct {
		Key int `json:"key"`
	}
	if err := DecodeJSONBodyWithOptions(req, &partial, opts); !errors.Is(err, iotest.ErrTimeout) || partial != nil {
		t.Fatalf("lost read error: %v, %v", partial, err)
	}
}

func TestJSONRejectsBeforeNextRead(t *testing.T) {
	opts := JSONOptions{RejectNull: true, MaxDepth: 2, MaxCollection: 2, MaxStringLength: 4, MaxKeyLength: 3}
	prefix := "{" + strings.Repeat(" ", 3000)
	for _, tc := range []struct {
		end  string
		want error
	}{
		{`!`, ErrInvalidJSON},
		{`}{`, ErrInvalidJSON},
		{`"a":1,"a":`, jsontext.ErrDuplicateName},
		{`"a":null,`, ErrNull},
		{`"a":[[`, ErrMaxDepth},
		{`"a":[1,2,true,`, ErrMaxCollection},
		{`"a":"12345"`, ErrMaxStringLength},
		{`"a":"12345`, ErrMaxStringLength},
		{`"a":"\ud83d\ude00x`, ErrMaxStringLength},
		{`"long":`, ErrMaxKeyLength},
		{`"long`, ErrMaxKeyLength},
		{`[n`, ErrInvalidJSON},
	} {
		for _, split := range []bool{false, true} {
			// A client may stop sending as soon as an invalid prefix arrives.
			// 客户端发出违规前缀后，可能迟迟不发下一块数据。
			pending := strings.NewReader(" ")
			body := io.MultiReader(strings.NewReader(prefix+tc.end), pending)
			if split {
				body = io.MultiReader(strings.NewReader(prefix), strings.NewReader(tc.end), pending)
			}
			req := httptest.NewRequest(http.MethodPost, "/", body)
			req.ContentLength = 30000
			var dst *map[string]any
			err := DecodeJSONBodyWithOptions(req, &dst, opts)
			if !errors.Is(err, tc.want) || pending.Len() == 0 || dst != nil {
				t.Fatalf("suffix %q, split=%v: err=%v, unread=%d, dst=%v", tc.end, split, err, pending.Len(), dst)
			}
		}
	}
}

func TestJSONBindingFailureStopsReading(t *testing.T) {
	type input struct {
		X string `json:"x"`
	}
	opts := JSONOptions{DisallowUnknownFields: true, RejectNull: true}
	for _, pad := range []int{0, 3000} {
		for _, tc := range []struct {
			body string
			want error
		}{
			{`{"bad":1,`, json.ErrUnknownName},
			{`{"x":true,`, nil},
			{`{"bad":1,"bad":`, jsontext.ErrDuplicateName},
		} {
			pending := strings.NewReader(`"next":null}`)
			body := io.MultiReader(strings.NewReader(tc.body+strings.Repeat(" ", pad)), pending)
			req := httptest.NewRequest("POST", "/", body)
			req.ContentLength = 30000
			var dst *input
			err := DecodeJSONBodyWithOptions(req, &dst, opts)
			_, semantic := errors.AsType[*json.SemanticError](err)
			if pending.Len() != int(pending.Size()) || dst != nil || (tc.want == nil && !semantic) || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Fatalf("%s pad=%d: err=%v unread=%d dst=%v", tc.body, pad, err, pending.Len(), dst)
			}
		}
	}
}

func TestJSONFieldFailureStopsReading(t *testing.T) {
	type node struct {
		ID       int    `json:"id"`
		Children []node `json:"children,omitempty"`
	}
	opts := JSONOptions{ValidateFields: true, DisallowUnknownFields: true}
	for _, prefix := range []string{`{}`, `{"id":null}`} {
		req := httptest.NewRequest("POST", "/", strings.NewReader(prefix+" "))
		req.Body = http.MaxBytesReader(httptest.NewRecorder(), req.Body, int64(len(prefix)))
		if err := DecodeJSONBodyWithOptions(req, new(node), opts); !errors.Is(err, ErrBodyTooLarge) {
			t.Fatalf("%s: field error masked body limit: %v", prefix, err)
		}
	}
	for _, tc := range []struct {
		prefix string
		want   error
	}{
		{`{}`, ErrMissingField},
		{`{"children":[{}`, ErrMissingField},
		{`{"children":[{"id":null`, ErrNull},
		{`{"unknown":1}`, json.ErrUnknownName},
		{`{"id":"wrong","children":[{}]}`, nil},
	} {
		for _, rd := range []io.Reader{strings.NewReader(tc.prefix), iotest.OneByteReader(strings.NewReader(tc.prefix))} {
			pending := strings.NewReader(" ")
			req := httptest.NewRequest("POST", "/", io.MultiReader(rd, pending))
			req.ContentLength = 30000
			var dst *node
			err := DecodeJSONBodyWithOptions(req, &dst, opts)
			if pending.Len() == 0 || dst != nil || !errors.Is(err, ErrInvalidJSON) {
				t.Fatalf("%T %s: err=%v, unread=%d, dst=%v", rd, tc.prefix, err, pending.Len(), dst)
			}
			if tc.want != nil {
				if !errors.Is(err, tc.want) {
					t.Fatalf("%s: got %v, want %v", tc.prefix, err, tc.want)
				}
			} else if sem, ok := errors.AsType[*json.SemanticError](err); !ok || sem.JSONPointer != "/id" {
				t.Fatalf("missing field masked earlier type error: %v", err)
			}
		}
	}
}

func TestDecodeJSONBodyErrorContract(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		body    string
		limit   int64
		wantErr error
	}{
		{
			name:    "invalid_json",
			body:    `{"name":`,
			wantErr: ErrInvalidJSON,
		},
		{
			name:    "duplicate_name",
			body:    `{"name":"kit","name":"other"}`,
			wantErr: ErrInvalidJSON,
		},
		{
			name:    "too_large",
			body:    `{"name":"kit"}`,
			limit:   4,
			wantErr: ErrBodyTooLarge,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tt.body))
			if tt.limit > 0 {
				req.Body = http.MaxBytesReader(httptest.NewRecorder(), req.Body, tt.limit)
			}

			var out map[string]any
			err := DecodeJSONBody(req, &out)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("DecodeJSONBody error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestDecodeJSONBodyWithOptionsRejectsUnknownFields(t *testing.T) {
	t.Parallel()

	type payload struct {
		Name string `json:"name"`
	}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"kit","extra":true}`))

	var out payload
	err := DecodeJSONBodyWithOptions(req, &out, JSONOptions{DisallowUnknownFields: true})
	if !errors.Is(err, ErrInvalidJSON) {
		t.Fatalf("DecodeJSONBodyWithOptions error = %v, want %v", err, ErrInvalidJSON)
	}
}

func TestDecodeJSONBodyAllowsUnknownFieldsByDefault(t *testing.T) {
	t.Parallel()

	type payload struct {
		Name string `json:"name"`
	}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"name":"kit","extra":true}`))

	var out payload
	if err := DecodeJSONBody(req, &out); err != nil {
		t.Fatalf("DecodeJSONBody error = %v", err)
	}
	if out.Name != "kit" {
		t.Fatalf("expected name kit, got %q", out.Name)
	}
}
