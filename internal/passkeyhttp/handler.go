// Package passkeyhttp shares the WebAuthn transport between auth adapters.
// Package passkeyhttp 在 auth 适配器之间共享 WebAuthn 传输处理。
package passkeyhttp

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"net/http"

	"github.com/Ithildur/EiluneKit/auth/passkey"
	"github.com/Ithildur/EiluneKit/http/decoder"
	"github.com/Ithildur/EiluneKit/http/middleware"
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/EiluneKit/internal/authroute"
	"github.com/go-chi/chi/v5"
	"github.com/invopop/jsonschema"
)

// Handler shares ceremony and management routes; adapters own session issuance.
// Handler 共享流程与管理路由；适配器负责会话签发。
type Handler struct {
	Service                  *passkey.Service
	Authenticate             routes.Middleware
	AuthenticateRegistration func(context.Context, string) (context.Context, error)
	UserID                   func(context.Context) (string, bool)
	Login                    func(context.Context, string, []byte) (any, error)
	AuthFailure              func(error) (int, string, string)
}

type request struct {
	Operation   string         `json:"operation" jsonschema:"enum=register.begin,enum=register.finish,enum=login.begin,enum=login.finish"`
	FlowID      string         `json:"flow_id,omitempty"`
	Name        string         `json:"name,omitempty"`
	Persistence string         `json:"persistence,omitempty" jsonschema:"enum=session,enum=persistent"`
	Credential  jsontext.Value `json:"credential,omitempty"`
}

func (request) JSONSchemaExtend(schema *jsonschema.Schema) {
	schema.Properties.Set("credential", &jsonschema.Schema{Type: "object"})
}

type renameRequest struct {
	Name string `json:"name"`
}
type listResponse struct {
	Credentials []passkey.Info `json:"credentials"`
}

// Routes builds relative routes with body limits and the adapter's rate limiter.
// Routes 构造相对路由，使用请求体限制及适配器的限流器。
func (h Handler) Routes(maxBody int64, rate routes.Middleware) []routes.Route {
	b := routes.NewBlueprint(routes.DefaultAuth(routes.AuthPublic))
	opts := []routes.RouteOption{
		routes.OperationID("PasskeyCeremony"),
		routes.Auth(routes.AuthOptional),
		routes.Security(routes.SecurityRequirement{}, authroute.Bearer()),
		routes.JSONBody(routes.SchemaOf[request]("PasskeyRequest"), true),
		routes.JSONResponse(http.StatusOK, "Begin: flow_id and options; register.finish: credential metadata; login.finish: the auth adapter's login response", routes.SchemaOf[any]("")),
		routes.Use(middleware.LimitBody(maxBody), middleware.RequireJSONBody),
		authroute.Errors(400, 401, 409, 413, 415, 429, 500, 503),
	}
	if rate != nil {
		opts = append(opts, routes.Use(rate))
	}
	b.Post("/passkey", "Register or authenticate a passkey; registration requires a user bearer token", h.ceremony, opts...)

	management := routes.NewBlueprint(routes.DefaultAuth(routes.AuthRequired), routes.DefaultMiddleware(h.Authenticate))
	security := routes.Security(authroute.Bearer())
	failures := authroute.Errors(400, 401, 404, 413, 415, 500, 503)
	id := routes.Parameters(routes.Parameter{Name: "id", In: routes.ParameterPath, Required: true, Schema: routes.SchemaOf[string]("")})
	management.Get("", "List passkeys", h.list, security, failures,
		routes.OperationID("ListPasskeys"),
		routes.JSONResponse(200, "Credentials", routes.SchemaOf[listResponse]("PasskeyListResponse")),
	)
	management.Patch("/{id}", "Rename passkey", h.rename, security, failures, id,
		routes.OperationID("RenamePasskey"),
		routes.JSONBody(routes.SchemaOf[renameRequest]("PasskeyRenameRequest"), true),
		routes.Use(middleware.LimitBody(maxBody), middleware.RequireJSONBody),
		routes.EmptyResponse(204, "Renamed"),
	)
	management.Delete("/{id}", "Delete passkey", h.delete, security, failures, id,
		routes.OperationID("DeletePasskey"),
		routes.EmptyResponse(204, "Deleted"),
	)
	b.Include("/passkeys", management)
	return b.Routes()
}

func (h Handler) ceremony(ctx context.Context, _ struct{}) (any, error) {
	r := routes.HTTP(ctx).Request
	defer r.Body.Close()
	var req request
	if err := authroute.Decode(r, &req, decoder.JSONOptions{DisallowUnknownFields: true}); err != nil {
		return nil, err
	}
	var result any
	var err error
	switch req.Operation {
	case "register.begin", "register.finish":
		ctx, err = h.AuthenticateRegistration(ctx, r.Header.Get("Authorization"))
		if err != nil {
			return nil, routes.Error(h.AuthFailure(err))
		}
		id, ok := h.UserID(ctx)
		if !ok {
			return nil, userRequired()
		}
		if req.Operation == "register.begin" {
			result, err = h.Service.BeginRegistration(ctx, id)
		} else {
			result, err = h.Service.FinishRegistration(ctx, id, req.FlowID, req.Name, req.Credential)
		}
	case "login.begin":
		if req.Persistence != "session" && req.Persistence != "persistent" {
			return nil, routes.Error(400, "invalid_persistence", "persistence must be session or persistent")
		}
		result, err = h.Service.BeginLogin(ctx, req.Persistence == "session")
	case "login.finish":
		return h.Login(ctx, req.FlowID, req.Credential)
	default:
		return nil, routes.Error(400, "invalid_operation", "unknown passkey operation")
	}
	if err != nil {
		return nil, Failure(err, h.AuthFailure)
	}
	return result, nil
}

func userRequired() error { return routes.Error(401, "unauthorized", "user authentication required") }

func (h Handler) list(ctx context.Context, _ struct{}) (listResponse, error) {
	id, ok := h.UserID(ctx)
	if !ok {
		return listResponse{}, userRequired()
	}
	items, err := h.Service.List(ctx, id)
	if err != nil {
		return listResponse{}, Failure(err, h.AuthFailure)
	}
	return listResponse{Credentials: items}, nil
}

func (h Handler) rename(ctx context.Context, _ struct{}) (struct{}, error) {
	r := routes.HTTP(ctx).Request
	defer r.Body.Close()
	id, ok := h.UserID(ctx)
	if !ok {
		return struct{}{}, userRequired()
	}
	var req renameRequest
	if err := authroute.Decode(r, &req, decoder.JSONOptions{DisallowUnknownFields: true}); err != nil {
		return struct{}{}, err
	}
	err := h.Service.Rename(ctx, id, chi.URLParam(r, "id"), req.Name)
	return struct{}{}, Failure(err, h.AuthFailure)
}

func (h Handler) delete(ctx context.Context, _ struct{}) (struct{}, error) {
	id, ok := h.UserID(ctx)
	if !ok {
		return struct{}{}, userRequired()
	}
	err := h.Service.Delete(ctx, id, chi.URLParam(routes.HTTP(ctx).Request, "id"))
	return struct{}{}, Failure(err, h.AuthFailure)
}

// Failure maps passkey failures before delegating authentication errors to the adapter.
// Failure 先映射通行密钥错误，其余认证错误交给适配器。
func Failure(err error, fallback func(error) (int, string, string)) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, passkey.ErrRejected):
		return routes.Error(401, "unauthorized", "invalid credentials")
	case errors.Is(err, passkey.ErrNotFound):
		return routes.Error(404, "passkey_not_found", "passkey not found")
	case errors.Is(err, passkey.ErrConflict):
		return routes.Error(409, "passkey_conflict", "passkey already exists")
	case errors.Is(err, passkey.ErrInvalidName):
		return routes.Error(400, "invalid_name", passkey.ErrInvalidName.Error())
	case errors.Is(err, passkey.ErrCapacity):
		return routes.Error(503, "passkey_unavailable", "passkey flow capacity reached")
	default:
		return routes.Error(fallback(err))
	}
}
