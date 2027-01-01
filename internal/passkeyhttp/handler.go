// Package passkeyhttp shares the WebAuthn transport between auth adapters.
// Package passkeyhttp 在 auth 适配器之间共享 WebAuthn 传输处理。
package passkeyhttp

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"net/http"

	"github.com/Ithildur/EiluneKit/auth/passkey"
	"github.com/Ithildur/EiluneKit/http/middleware"
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/EiluneKit/internal/authroute"
	"github.com/Ithildur/EiluneKit/internal/httproute"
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
	MapAuthError             func(context.Context, error) error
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

type renameBody struct {
	Name string `json:"name"`
}

type renameRequest struct {
	ID   string     `path:"id"`
	Body renameBody `body:"json"`
}

type deleteRequest struct {
	ID string `path:"id"`
}

type listResponse struct {
	Credentials []passkey.Info `json:"credentials"`
}

// Routes builds relative routes with body limits and the adapter's rate limiter.
// Routes 构造相对路由，使用请求体限制及适配器的限流器。
func (h Handler) Routes(maxBody int64, rate routes.Middleware) []routes.Route {
	b := routes.NewBlueprint()
	b.Auth(routes.AuthPublic)
	b.StrictJSON(true)
	b.Post("/passkey", "Register or authenticate a passkey; registration requires a user bearer token", h.ceremony,
		routes.OperationID("PasskeyCeremony"),
		routes.Auth(routes.AuthOptional),
		routes.Security(routes.SecurityRequirement{}, authroute.Bearer()),
		routes.JSONBody(routes.SchemaOf[request]("PasskeyRequest"), true),
		routes.JSONResponse(http.StatusOK, "Begin: flow_id and options; register.finish: credential metadata; login.finish: the auth adapter's login response", routes.SchemaOf[any]("")),
		// Reject unsupported media types before counting a ceremony attempt.
		// 在计入流程限流次数前拒绝不支持的媒体类型。
		routes.Use(middleware.LimitBody(maxBody), middleware.RequireJSONBody),
		authroute.LoginRateLimit(rate),
		authroute.ErrorResponses(400, 401, 409, 413, 415, 500, 503),
	)

	management := routes.NewBlueprint()
	management.Auth(routes.AuthRequired)
	management.Use(h.Authenticate)
	security := routes.Security(authroute.Bearer())
	failures := authroute.ErrorResponses(400, 401, 404, 413, 415, 500, 503)
	management.Get("", "List passkeys", h.list, security, failures,
		routes.OperationID("ListPasskeys"),
		routes.JSONResponse(200, "Credentials", routes.SchemaOf[listResponse]("PasskeyListResponse")),
	)
	management.Patch("/{id}", "Rename passkey", h.rename, security, failures,
		routes.OperationID("RenamePasskey"),
		routes.JSONBody(routes.SchemaOf[renameBody]("PasskeyRenameRequest"), true),
		routes.Use(middleware.LimitBody(maxBody), middleware.RequireJSONBody, h.requireUser),
		routes.EmptyResponse(204, "Renamed"),
	)
	management.Delete("/{id}", "Delete passkey", h.delete, security, failures,
		routes.OperationID("DeletePasskey"),
		routes.EmptyResponse(204, "Deleted"),
	)
	b.Include("/passkeys", management)
	return b.Routes()
}

func (h Handler) ceremony(ctx context.Context, req request) (any, error) {
	var result any
	var err error
	switch req.Operation {
	case "register.begin", "register.finish":
		authenticated, authErr := h.AuthenticateRegistration(ctx, routes.HTTP(ctx).Request.Header.Get("Authorization"))
		if authErr != nil {
			return nil, h.MapAuthError(ctx, authErr)
		}
		ctx = authenticated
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
		result, err = h.Login(ctx, req.FlowID, req.Credential)
	default:
		return nil, routes.Error(400, "invalid_operation", "unknown passkey operation")
	}
	if err != nil {
		return nil, h.mapError(ctx, err)
	}
	return result, nil
}

func userRequired() error { return routes.Error(401, "unauthorized", "user authentication required") }

// RBAC also authenticates API tokens. Reject them before binding the rename body.
// RBAC 也接受 API 令牌，必须在绑定重命名请求体前拒绝这类主体。
func (h Handler) requireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := h.UserID(r.Context()); !ok {
			authroute.WriteError(w, r, userRequired())
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h Handler) list(ctx context.Context, _ struct{}) (listResponse, error) {
	id, ok := h.UserID(ctx)
	if !ok {
		return listResponse{}, userRequired()
	}
	items, err := h.Service.List(ctx, id)
	if err != nil {
		return listResponse{}, h.mapError(ctx, err)
	}
	return listResponse{Credentials: items}, nil
}

func (h Handler) rename(ctx context.Context, req renameRequest) (struct{}, error) {
	id, _ := h.UserID(ctx)
	err := h.Service.Rename(ctx, id, req.ID, req.Body.Name)
	return struct{}{}, h.mapError(ctx, err)
}

func (h Handler) delete(ctx context.Context, req deleteRequest) (struct{}, error) {
	id, ok := h.UserID(ctx)
	if !ok {
		return struct{}{}, userRequired()
	}
	err := h.Service.Delete(ctx, id, req.ID)
	return struct{}{}, h.mapError(ctx, err)
}

func (h Handler) mapError(ctx context.Context, err error) error {
	switch {
	case err == nil, httproute.RequestCanceled(ctx, err):
		return err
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
		return h.MapAuthError(ctx, err)
	}
}
