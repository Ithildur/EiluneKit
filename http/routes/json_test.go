package routes_test

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Ithildur/EiluneKit/http/decoder"
	"github.com/Ithildur/EiluneKit/http/middleware"
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/EiluneKit/tools/openapi"
	"github.com/getkin/kin-openapi/openapi3"
)

func postJSON(h http.Handler, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestEarlyJSONRejectionOnKeepAlive(t *testing.T) {
	type input struct {
		N    int `json:"n"`
		Rows []struct {
			Enabled bool `json:"enabled"`
		} `json:"rows,omitempty"`
	}
	api := routes.NewBlueprint()
	api.JSONOptions(decoder.JSONOptions{RejectNull: true})
	api.Post("/", "", func(_ context.Context, in input) (int, error) { return in.N, nil })
	api.Post("/guarded", "", noContent, routes.Use(middleware.RequireJSONBody), routes.Auth(routes.AuthRequired))
	api.Post("/fields", "", func(_ context.Context, in input) (int, error) { return in.N, nil },
		routes.JSONOptions(decoder.JSONOptions{ValidateFields: true}))
	api.Post("/optional", "", func(_ context.Context, in struct {
		Body *input `body:"json,optional"`
	}) (int, error) {
		if in.Body == nil {
			return -1, nil
		}
		return in.Body.N, nil
	})
	api.Post("/items/{id}", "", func(_ context.Context, in struct {
		ID   int   `path:"id"`
		Body input `body:"json"`
	}) (int, error) {
		return in.Body.N, nil
	})
	const bodyLimit = 8 << 10
	handler := middleware.LimitBody(bodyLimit)(mustHandler(t, api.Routes()))
	srv := httptest.NewServer(middleware.Recover(middleware.RecoverOptions{})(handler))
	defer srv.Close()
	conn, err := net.DialTimeout("tcp", srv.Listener.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	exchange := func(data string, status int, body string) {
		t.Helper()
		if _, err := io.WriteString(conn, data); err != nil {
			t.Fatal(err)
		}
		resp, err := http.ReadResponse(reader, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		got, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != status || string(got) != body {
			t.Fatalf("status %d, body %s, err %v", resp.StatusCode, got, err)
		}
	}
	const head = "POST / HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: "
	const prefix = `{"n":null`
	exchange(head+"30000\r\n\r\n"+prefix, 400, `{"code":"invalid_json","message":"invalid json"}`)
	rest := "}" + strings.Repeat(" ", 30000-len(prefix)-1)
	exchange(rest+head+"7\r\n\r\n"+`{"n":1}`, 200, "1")

	const chunks = "POST /optional HTTP/1.1\r\nHost: localhost\r\nTransfer-Encoding: chunked\r\n"
	const stream = chunks + "Content-Type: application/json\r\n\r\n"
	exchange(chunks+"\r\n0\r\n\r\n", 200, "-1")
	exchange(stream+"0\r\n\r\n", 200, "-1")
	exchange(stream+"9\r\n"+prefix+"\r\n", 400, `{"code":"invalid_json","message":"invalid json"}`)
	exchange("0\r\n\r\n"+stream+"1\r\n{\r\n6\r\n"+`"n":3}`+"\r\n0\r\n\r\n", 200, "3")
	// Stop a 4097-byte chunk at byte 4096, with and without a separate first chunk.
	// 在 4097 字节的分块传到第 4096 字节时暂停，覆盖有无独立首块两种情况。
	for _, first := range []string{"", "1\r\n \r\n"} {
		exchange(stream+first+"1001\r\n"+strings.Repeat(" ", 4095)+"!", 400, `{"code":"invalid_json","message":"invalid json"}`)
		exchange(" \r\n0\r\n\r\n"+head+"7\r\n\r\n"+`{"n":4}`, 200, "4")
	}
	exchange(chunks+"Content-Type: text/plain\r\n\r\n", 415, `{"code":"unsupported_media_type","message":"content-type must be application/json"}`)
	exchange("0\r\n\r\n"+head+"7\r\n\r\n"+`{"n":4}`, 200, "4")

	fields := strings.Replace(head, "POST / ", "POST /fields ", 1)
	for _, partial := range []string{`{}`, `{"rows":[{}`, `{"rows":[{"enabled":null`} {
		exchange(fields+"30000\r\n\r\n"+partial, 400, `{"code":"invalid_json","message":"invalid json"}`)
		exchange(strings.Repeat(" ", 30000-len(partial))+fields+"7\r\n\r\n"+`{"n":0}`, 200, "0")
	}

	params := strings.Replace(head, "POST / ", "POST /items/bad ", 1)
	exchange(params+"30000\r\n\r\n", 400, `{"code":"invalid_parameter","message":"invalid path parameter: id"}`)
	exchange(strings.Repeat(" ", 30000)+head+"7\r\n\r\n"+`{"n":2}`, 200, "2")

	const text = "POST / HTTP/1.1\r\nHost: localhost\r\nContent-Type: text/plain\r\nContent-Length: 30000\r\n\r\n"
	exchange(strings.Replace(text, "POST / ", "POST /guarded ", 1)+"!", 415,
		`{"code":"unsupported_media_type","message":"content-type must be application/json"}`)
	exchange(strings.Repeat(" ", 29999)+strings.Replace(head, "POST / ", "POST /guarded ", 1)+"30000\r\n\r\n", 401,
		`{"code":"unauthorized","message":"authentication required"}`)
	exchange(strings.Repeat(" ", 30000)+head+"7\r\n\r\n"+`{"n":3}`, 200, "3")
	exchange(text+"!", 415, `{"code":"unsupported_media_type","message":"content-type must be application/json"}`)
	exchange(strings.Repeat(" ", 29999)+head+"30000\r\n\r\n{"+strings.Repeat(" ", bodyLimit),
		413, `{"code":"body_too_large","message":"request body too large"}`)
}

func TestJSONBodyBinding(t *testing.T) {
	type options struct {
		Count int `json:"count,omitzero"`
	}
	type request struct {
		ID   int      `path:"id"`
		Body *options `body:"json,optional"`
	}
	api := routes.NewBlueprint()
	api.JSONOptions(decoder.JSONOptions{
		DisallowUnknownFields: true, ValidateFields: true, MaxCollection: 2,
	})
	api.Post("/options/{id}", "", func(_ context.Context, req request) (int, error) {
		if req.Body == nil {
			return -1, nil
		}
		return req.ID + req.Body.Count, nil
	}, routes.OperationID("options"))
	api.Post("/empty", "", func(context.Context, struct {
		Body struct{} `body:"json"`
	}) (int, error) {
		return 1, nil
	}, routes.OperationID("empty"))
	api.Post("/raw", "", func(_ context.Context, req struct {
		Body jsontext.Value `body:"json"`
	}) (jsontext.Value, error) {
		return req.Body, nil
	}, routes.OperationID("raw"))
	api.Post("/labels", "", func(_ context.Context, req struct {
		Body map[int64]*string `body:"json"`
	}) (map[int64]*string, error) {
		return req.Body, nil
	}, routes.OperationID("labels"))
	list := api.Routes()
	h := mustHandler(t, list)
	doc := generateTypedOpenAPI(t, list)
	for _, tc := range []struct {
		path, body string
		status     int
		want       string
	}{
		{"/options/{id}", "", 200, "-1"},
		{"/options/{id}", "{}", 200, "7"},
		{"/options/{id}", `{"count":2}`, 200, "9"},
		{"/options/{id}", `{"id":1}`, 400, ""},
		{"/options/{id}", `{"count":null}`, 400, ""},
		{"/options/{id}", "null", 400, ""},
		{"/options/{id}", "  ", 400, ""},
		{"/empty", "", 400, ""},
		{"/empty", "{}", 200, "1"},
		{"/empty", `{"extra":1}`, 400, ""},
		{"/raw", "null", 400, ""},
		{"/raw", `[null,1]`, 200, `[null,1]`},
		{"/raw", `[1,2,3]`, 400, ""},
		{"/labels", `{"-1":"red"}`, 200, `{"-1":"red"}`},
		{"/labels", `{"0":null,"2":"blue"}`, 200, ""},
		{"/labels", `{"a":"red"}`, 400, ""},
		{"/labels", `{"-1":42}`, 400, ""},
	} {
		w := postJSON(h, strings.Replace(tc.path, "{id}", "7", 1), tc.body)
		if w.Code != tc.status || tc.want != "" && w.Body.String() != tc.want {
			t.Fatalf("%s %q: HTTP %d %s", tc.path, tc.body, w.Code, w.Body)
		}
		body := doc.Paths.Value(tc.path).Post.RequestBody.Value
		if body.Required != (tc.path != "/options/{id}") {
			t.Errorf("%s: required = %t", tc.path, body.Required)
		}
		if strings.TrimSpace(tc.body) == "" {
			continue
		}
		var data any
		if err := json.Unmarshal([]byte(tc.body), &data); err != nil {
			t.Fatal(err)
		}
		err := body.Content["application/json"].Schema.Value.VisitJSON(data, openapi3.EnableJSONSchema2020())
		if (err == nil) != (tc.status == 200) {
			t.Errorf("%s %s: schema disagrees with HTTP %d: %v", tc.path, tc.body, tc.status, err)
		}
	}
}

func TestTypedJSONFields(t *testing.T) {
	type payload struct {
		Name  *string `json:"name"`
		Count int     `json:"count,omitzero"`
		Rows  []struct {
			Enabled bool `json:"enabled"`
		} `json:"rows"`
	}
	type input struct {
		ID   int     `path:"id"`
		Body payload `body:"json"`
	}
	handle := func(_ context.Context, req input) (int, error) { return req.ID, nil }
	child := routes.NewBlueprint()
	child.Post("/{id}", "", handle, routes.OperationID("validate"))
	child.Post("/{id}/default", "", handle, routes.OperationID("reset"), routes.JSONOptions(decoder.JSONOptions{}))
	api := routes.NewBlueprint()
	api.JSONOptions(decoder.JSONOptions{ValidateFields: true})
	api.MapBindingError(func(_ *http.Request, e routes.BindingError) error {
		if e.Kind != routes.InvalidJSON || e.Source != routes.SourceBody || !errors.Is(e, decoder.ErrInvalidJSON) {
			t.Fatalf("binding: %+v", e)
		}
		if errors.Is(e, decoder.ErrMissingField) {
			field, ok := errors.AsType[*json.SemanticError](e)
			if !ok {
				t.Fatalf("missing location: %v", e.Err)
			}
			return routes.JSONError(422, field.JSONPointer)
		}
		return nil
	})
	api.Include("/items", child)
	list := api.Routes()
	h := mustHandler(t, list)
	contract := generateTypedOpenAPI(t, list).Paths.Value("/items/{id}").Post.RequestBody.Value.Content["application/json"].Schema.Value
	for _, tc := range []struct {
		body   string
		status int
		want   string
	}{
		{`{"name":null,"rows":[{"enabled":false}]}`, 200, "7"},
		{`{"name":"","count":0,"rows":[]}`, 200, "7"},
		{`{"name":"","count":null,"rows":[]}`, 400, ""},
		{`{"name":"","rows":[{"enabled":null}]}`, 400, ""},
		{`{"rows":[]}`, 422, `"/name"`},
		{`{"name":null,"rows":[{"enabled":false},{}]}`, 422, `"/rows/1/enabled"`},
	} {
		var data any
		if err := json.Unmarshal([]byte(tc.body), &data); err != nil {
			t.Fatal(err)
		}
		w := postJSON(h, "/items/7", tc.body)
		err := contract.VisitJSON(data, openapi3.EnableJSONSchema2020())
		if (err == nil) != (tc.status == 200) || w.Code != tc.status || tc.want != "" && w.Body.String() != tc.want {
			t.Errorf("%s: HTTP %d %s, schema %v", tc.body, w.Code, w.Body, err)
		}
	}
	if w := postJSON(h, "/items/7/default", `{"count":null}`); w.Code != 200 {
		t.Fatalf("override: %d %s", w.Code, w.Body)
	}
}

func TestTypedJSONOptions(t *testing.T) {
	type node struct {
		Name  *string        `json:"name,omitempty"`
		Next  *node          `json:"next,omitzero"`
		List  []*string      `json:"list,omitempty"`
		Attrs map[string]any `json:"attrs,omitempty"`
		Other any            `json:"other,omitempty"`
		Raw   jsontext.Value `json:"raw,omitempty"`
		Small []int          `json:"small,omitempty" jsonschema:"maxItems=1"`
	}
	echo := func(_ context.Context, req node) (node, error) { return req, nil }
	child := routes.NewBlueprint()
	child.Post("/strict", "", echo, routes.OperationID("strict"))
	child.Post("/loose", "", echo, routes.OperationID("loose"), routes.StrictJSON(false))
	child.Post("/reset", "", echo, routes.OperationID("reset"), routes.JSONOptions(decoder.JSONOptions{}))
	child.Post("/large", "", echo, routes.OperationID("large"),
		routes.JSONOptions(decoder.JSONOptions{MaxCollection: 3}), routes.StrictJSON(true))
	api := routes.NewBlueprint()
	api.Include("/api", child)
	api.JSONOptions(decoder.JSONOptions{
		RejectNull: true, MaxCollection: 2, MaxDepth: 8, MaxStringLength: 8, MaxKeyLength: 8,
	})
	api.StrictJSON(true)
	list := api.Routes()
	api.JSONOptions(decoder.JSONOptions{})
	if w := postJSON(mustHandler(t, api.Routes()), "/api/strict", `{"extra":null}`); w.Code != 200 {
		t.Fatalf("reset did not replace the group policy: %d %s", w.Code, w.Body)
	}
	h := mustHandler(t, list)
	doc := generateTypedOpenAPI(t, list)
	routes.JSONOptions(decoder.JSONOptions{})(&list[0])
	for _, route := range list {
		op := doc.Paths.Value(route.Path).Post
		in := op.RequestBody.Value.Content["application/json"].Schema.Value
		out := op.Responses.Status(200).Value.Content["application/json"].Schema.Value
		if out.Properties["name"].Value.VisitJSON(nil) == nil || out.Properties["next"].Value.VisitJSON(nil) == nil ||
			out.Properties["list"].Value.VisitJSON([]any{nil, nil, nil, nil}) != nil || in.Properties["name"].Value.MaxLength != nil {
			t.Fatalf("%s: request constraints leaked or bytes became character limits", route.Path)
		}
		if limit := in.Properties["small"].Value.MaxItems; limit == nil || *limit != 1 {
			t.Fatalf("%s: lost tighter field limit", route.Path)
		}
	}
	for _, tc := range []struct {
		body   string
		accept []string
	}{
		{`{"next":{"name":"ok"},"list":["a","b"]}`, []string{"strict", "loose", "reset", "large"}},
		{`{"next":{"name":null}}`, []string{"reset", "large"}},
		{`{"list":[null]}`, []string{"reset", "large"}},
		{`{"list":["a","b","c"]}`, []string{"reset", "large"}},
		{`{"attrs":{"a":1,"b":2,"c":3}}`, []string{"reset", "large"}},
		{`{"attrs":{"x":[null]}}`, []string{"reset", "large"}},
		{`{"other":null}`, []string{"reset", "large"}},
		{`{"raw":{"x":[null]}}`, []string{"reset", "large"}},
		{`{"raw":[1,2,3]}`, []string{"reset", "large"}},
		{`{"name":"x","list":[],"next":{}}`, []string{"reset", "large"}},
		{`{"extra":{"x":1}}`, []string{"loose", "reset"}},
		{`{"extra":{"x":null}}`, []string{"reset"}},
		{`{"extra":[1,2,3]}`, []string{"reset"}},
	} {
		var data any
		if err := json.Unmarshal([]byte(tc.body), &data); err != nil {
			t.Fatal(err)
		}
		for _, route := range list {
			want := slices.Contains(tc.accept, route.OperationID)
			w := postJSON(h, route.Path, tc.body)
			op := doc.Paths.Value(route.Path).Post
			in := op.RequestBody.Value.Content["application/json"].Schema.Value
			err := in.VisitJSON(data, openapi3.EnableJSONSchema2020())
			if (err == nil) != want || (w.Code == 200) != want {
				t.Errorf("%s %s want accepted=%t: HTTP %d, schema %v", route.Path, tc.body, want, w.Code, err)
			}
		}
	}
}

func TestEmbeddedJSONContract(t *testing.T) {
	type nested struct {
		Data int `json:"data"`
	}
	type extra struct {
		Inner nested `json:",embed"`
		Flag  string `json:"flag"`
	}
	type details struct {
		Data jsontext.Value `json:"data"`
		Flag bool           `json:"flag"`
	}
	type item struct {
		Extra extra   `json:",embed"`
		Info  details `json:",embed"`
	}
	api := routes.NewBlueprint()
	echo := func(_ context.Context, req item) (item, error) { return req, nil }
	api.Post("/", "", echo, routes.OperationID("echo"))
	api.Post("/strict", "", echo, routes.OperationID("strict"),
		routes.JSONOptions(decoder.JSONOptions{DisallowUnknownFields: true, RejectNull: true}))
	api.Get("/details", "", func(context.Context, struct{}) (details, error) {
		return details{Data: jsontext.Value("null")}, nil
	}, routes.OperationID("details"))
	list := api.Routes()
	h := mustHandler(t, list)
	doc := generateTypedOpenAPI(t, list)
	for _, path := range []string{"/", "/strict"} {
		op := doc.Paths.Value(path).Post
		in := op.RequestBody.Value.Content["application/json"].Schema.Value
		out := op.Responses.Status(200).Value.Content["application/json"].Schema.Value
		if in.Properties["flag"] != nil || out.Properties["flag"] != nil {
			t.Fatalf("%s: conflicting flag fields must cancel each other", path)
		}
		const body = `{"data":{"nested":null}}`
		var value any
		if err := json.Unmarshal([]byte(body), &value); err != nil {
			t.Fatal(err)
		}
		w := postJSON(h, path, body)
		err := in.VisitJSON(value, openapi3.EnableJSONSchema2020())
		want := path == "/"
		if (err == nil) != want || (w.Code == 200) != want || want && w.Body.String() != body {
			t.Errorf("%s: HTTP %d %s, schema %v", path, w.Code, w.Body, err)
		}
		if err := out.VisitJSON(value, openapi3.EnableJSONSchema2020()); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
}

type rawAlias struct{ jsontext.Value }

func (rawAlias) JSONSchemaAlias() any { return jsontext.Value(nil) }

func TestJSONSchemaFieldSelection(t *testing.T) {
	type leaf struct {
		Hidden string `json:"hidden"`
		//lint:ignore SA5008 Test the literal dash key. Go 1.27 rejects the suggested single quotes.
		Dash    string `json:"-,omitempty" jsonschema:"maxLength=4"`
		Ignored int    `json:"-"`
	}
	type Shadow struct {
		Inner leaf `json:"x,omitempty"`
	}
	type Flags struct {
		Active bool `json:"active,omitempty"`
		Count  int  `json:"count,omitempty"`
	}
	type record struct {
		X       string `json:"x,omitempty"`
		Shadow  `json:",embed"`
		*Flags  `json:",embed"`
		Body    leaf   `json:",embed"`
		Alias   string `json:"Body"`
		Private struct {
			Internal string `json:"internal,omitempty"`
		} `json:",embed" jsonschema:"-"`
	}
	type envelope struct {
		Payload rawAlias `json:"payload,omitempty"`
	}
	type mixed struct {
		Page int `query:"page"`
		Body struct {
			Fields leaf `json:",embed"`
		} `body:"json"`
	}
	type tagged struct {
		Fields struct {
			Count int `json:"count"`
		} `json:",embed,inline"`
		Data struct {
			ID    int    `json:"id,inline,string"`
			Label string `json:"label,omitempty,inline"`
		} `json:",inline"`
		Extra map[string]int `json:",inline,embed"`
	}
	api := routes.NewBlueprint()
	api.StrictJSON(true)
	api.Post("/record", "", func(_ context.Context, v record) (record, error) { return v, nil }, routes.OperationID("record"))
	api.Post("/raw", "", func(_ context.Context, v envelope) (envelope, error) { return v, nil }, routes.OperationID("raw"))
	api.Post("/mixed", "", func(_ context.Context, v mixed) (leaf, error) { return v.Body.Fields, nil }, routes.OperationID("mixed"))
	api.Post("/tags", "", func(_ context.Context, v tagged) (tagged, error) { return v, nil }, routes.OperationID("tags"),
		routes.JSONOptions(decoder.JSONOptions{ValidateFields: true, DisallowUnknownFields: true}))
	list := api.Routes()
	h := mustHandler(t, list)
	doc := generateTypedOpenAPI(t, list)
	for _, tc := range []struct{ path, body string }{
		{"/record", `{"x":"direct","Body":"kept","hidden":"inside"}`},
		{"/record", `{"active":false,"count":0,"Body":"kept","hidden":"inside"}`},
		{"/raw", `{"payload":null}`},
		{"/raw", `{"payload":{"n":1}}`},
		{"/mixed", `{"hidden":"inside"}`},
		{"/mixed", `{"hidden":"inside","-":"kept"}`},
		{"/tags", `{"count":0,"Data":{"id":"1"},"other":2}`},
	} {
		w := postJSON(h, tc.path, tc.body)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", tc.body, w.Code, w.Body.String())
		}
		op := doc.Paths.Value(tc.path).Post
		in := op.RequestBody.Value.Content["application/json"].Schema.Value
		out := op.Responses.Status(200).Value.Content["application/json"].Schema.Value
		var sent, received any
		if err := json.Unmarshal([]byte(tc.body), &sent); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(w.Body.Bytes(), &received); err != nil {
			t.Fatal(err)
		}
		if err := in.VisitJSON(sent, openapi3.EnableJSONSchema2020()); err != nil {
			t.Fatalf("request %s: %v", tc.body, err)
		}
		if err := out.VisitJSON(received, openapi3.EnableJSONSchema2020()); err != nil {
			t.Fatalf("response %s: %v", w.Body.String(), err)
		}
	}
	recordSchema := doc.Paths.Value("/record").Post.RequestBody.Value.Content["application/json"].Schema.Value
	if recordSchema.Properties["internal"] != nil || !slices.Contains(recordSchema.Required, "Body") {
		t.Fatal("embedded fields changed the visible or required properties")
	}
	raw := doc.Paths.Value("/raw").Post.Responses.Status(200).Value.Content["application/json"].Schema.Value
	if raw.VisitJSON(map[string]any{"payload": nil}, openapi3.EnableJSONSchema2020()) == nil {
		t.Fatal("omitted null leaked into the response schema")
	}
	body := doc.Paths.Value("/mixed").Post.RequestBody.Value.Content["application/json"].Schema.Value
	if body.Properties["Ignored"] != nil || body.VisitJSON(map[string]any{"hidden": "ok", "-": "too long"}) == nil {
		t.Fatal("incorrect field selection or constraints for the literal dash key")
	}
	if body.Properties["hidden"] == nil || body.VisitJSON(map[string]any{"hidden": "ok", "page": 1.0}) == nil {
		t.Fatal("mixed request lost its embedded field or its unknown-field policy")
	}
}

func TestJSONDecoder(t *testing.T) {
	type payload struct {
		Value string `json:"value"`
	}
	type mixed struct {
		Body *payload `body:"json"`
		ID   int      `path:"id"`
	}
	type wire struct {
		Alias string `json:"alias"`
	}
	opts := decoder.JSONOptions{RejectNull: true, ValidateFields: true, MaxDepth: 2}
	calls := 0
	api := routes.NewBlueprint()
	api.JSONOptions(opts)
	api.JSONDecoder(func(r *http.Request, dst any, got decoder.JSONOptions) error {
		calls++
		if got != opts {
			t.Fatalf("options = %+v", got)
		}
		if _, ok := dst.(**payload); !ok {
			t.Fatalf("decoder destination = %T, want **payload", dst)
		}
		return decoder.DecodeJSONBodyWithOptions(r, dst, got)
	})
	child := routes.NewBlueprint()
	child.Post("/mixed/{id}", "", func(_ context.Context, v mixed) (int, error) { return v.ID, nil }, routes.OperationID("mixed"))
	child.Post("/stream", "", func(_ context.Context, req struct {
		Body *payload `body:"json,optional"`
	}) (*payload, error) {
		return req.Body, nil
	}, routes.OperationID("stream"))
	child.Post("/custom", "", func(_ context.Context, v payload) (string, error) { return v.Value, nil },
		routes.OperationID("custom"), routes.StrictJSON(true), routes.Use(middleware.LimitBody(20)),
		routes.JSONBody(routes.SchemaOf[wire]("CustomInput"), true),
		routes.JSONDecoder(func(r *http.Request, dst any, got decoder.JSONOptions) error {
			if !got.DisallowUnknownFields || got.MaxDepth != 2 || !got.RejectNull || !got.ValidateFields {
				t.Fatalf("custom options = %+v", got)
			}
			var value *wire
			if err := json.UnmarshalRead(r.Body, &value); err != nil || value == nil {
				return err
			}
			*dst.(**payload) = &payload{Value: value.Alias}
			return nil
		}), routes.MapBindingError(func(_ *http.Request, e routes.BindingError) error {
			if errors.Is(e, decoder.ErrNull) {
				return routes.JSONError(422, "null")
			}
			return nil
		}))
	api.Add(child.Routes()...)
	h := mustHandler(t, api.Routes())
	for _, tc := range []struct {
		path, body string
		code       int
		want       string
	}{
		{"/mixed/9", `{"id":0,"value":"ok"}`, 200, "9"},
		{"/mixed/9", "", 400, ""},
		{"/mixed/9", `{"value":null}`, 400, ""},
		{"/mixed/invalid", "{}", 400, ""},
		{"/custom", `{"alias":"ok"}`, 200, `"ok"`},
		{"/custom", `{"alias":"too long for body"}`, 413, ""},
		{"/custom", "null", 422, `"null"`},
		{"/custom", "", 400, ""},
	} {
		w := postJSON(h, tc.path, tc.body)
		if w.Code != tc.code || tc.want != "" && w.Body.String() != tc.want {
			t.Errorf("%s: %d %s", tc.path, w.Code, w.Body)
		}
	}
	r := httptest.NewRequest("POST", "/mixed/9", strings.NewReader("{}"))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 415 || calls != 2 {
		t.Fatalf("decoder ran before parameter/media checks: %d, calls %d", w.Code, calls)
	}
	for _, tc := range []struct {
		body, want string
		calls      int
	}{
		{"", "null", 0},
		{`{"value":"ok"}`, `{"value":"ok"}`, 1},
	} {
		before := calls
		r := httptest.NewRequest("POST", "/stream", io.NopCloser(strings.NewReader(tc.body)))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 || w.Body.String() != tc.want || calls-before != tc.calls {
			t.Errorf("stream %q: %d %s, decoder calls %d", tc.body, w.Code, w.Body, calls-before)
		}
	}
	doc := generateTypedOpenAPI(t, api.Routes())
	in := doc.Paths.Value("/custom").Post.RequestBody.Value.Content["application/json"].Schema
	if in.Ref != "#/components/schemas/CustomInput" || in.Value.Properties["alias"] == nil || in.Value.Properties["value"] != nil {
		t.Fatal("lost custom decoder's explicit wire schema")
	}
}

func TestJSONOmission(t *testing.T) {
	type model struct {
		Plain    *string  `json:"plain"`
		Empty    *string  `json:"empty,omitempty"`
		Zero     *string  `json:"zero,omitzero"`
		Double   **string `json:"double,omitzero"`
		Explicit *string  `json:"explicit,omitempty" jsonschema:"nullable"`
		Active   bool     `json:"active,omitempty"`
		Count    int      `json:"count,omitzero"`
	}
	api := routes.NewBlueprint()
	api.StrictJSON(true)
	api.Post("/", "", func(_ context.Context, v model) (model, error) {
		v.Double = new((*string)(nil))
		return v, nil
	}, routes.OperationID("echo"))
	list := api.Routes()
	op := generateTypedOpenAPI(t, list).Paths.Value("/").Post
	in := op.RequestBody.Value.Content["application/json"].Schema.Value
	out := op.Responses.Status(200).Value.Content["application/json"].Schema.Value
	const body = `{"plain":null,"empty":null,"zero":null}`
	w := postJSON(mustHandler(t, list), "/", body)
	if w.Code != 200 || w.Body.String() != `{"plain":null,"double":null,"active":false}` {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if slices.Contains(in.Required, "active") || !slices.Contains(out.Required, "active") || slices.Contains(out.Required, "count") {
		t.Fatalf("omitempty and omitzero: input %v, output %v", in.Required, out.Required)
	}
	for _, name := range []string{"plain", "empty", "zero", "double", "explicit"} {
		wantNull := name != "empty" && name != "zero"
		if in.Properties[name].Value.VisitJSON(nil) != nil || (out.Properties[name].Value.VisitJSON(nil) == nil) != wantNull ||
			slices.Contains(in.Required, name) != (name == "plain") || slices.Contains(out.Required, name) != (name == "plain") {
			t.Errorf("incorrect presence or nullability: %s", name)
		}
	}
	routes.JSONOptions(decoder.JSONOptions{RejectNull: true})(&list[0])
	if _, err := openapi.Generate(list, openapi.Options{Title: "API", Version: "1"}); err == nil || !strings.Contains(err.Error(), "RejectNull") || !strings.Contains(err.Error(), "explicit") {
		t.Fatalf("missing nullable conflict: %v", err)
	}
	routes.JSONOptions(decoder.JSONOptions{ValidateFields: true})(&list[0])
	generateTypedOpenAPI(t, list)
	type conflict struct {
		Count int `json:"count" jsonschema:"nullable"`
	}
	api.Post("/count", "", func(context.Context, conflict) (int, error) { return 0, nil },
		routes.OperationID("count"), routes.JSONOptions(decoder.JSONOptions{ValidateFields: true}))
	if _, err := openapi.Generate(api.Routes(), openapi.Options{Title: "API", Version: "1"}); err == nil || !strings.Contains(err.Error(), "ValidateFields") || !strings.Contains(err.Error(), "count") {
		t.Fatalf("missing nullable conflict: %v", err)
	}
}
