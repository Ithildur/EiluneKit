package rbachttp

import (
	"context"

	authcore "github.com/Ithildur/EiluneKit/auth"
	authhttp "github.com/Ithildur/EiluneKit/auth/http"
	"github.com/Ithildur/EiluneKit/auth/passkey"
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/EiluneKit/internal/passkeyhttp"
)

func (h *Handler) passkeyRoutes() []routes.Route {
	transport := passkeyhttp.Handler{
		Service:      h.options.Passkeys,
		Authenticate: h.middleware.RequireAuth(),
		AuthenticateRegistration: func(ctx context.Context, header string) (context.Context, error) {
			_, authenticated, err := h.middleware.principal(ctx, header)
			return authenticated, err
		},
		UserID: func(ctx context.Context) (string, bool) {
			p, ok := authcore.PrincipalFromContext(ctx)
			return p.Subject, ok && p.Kind == authcore.PrincipalKindUser
		},
		Login:       h.handlePasskeyLogin,
		AuthFailure: authFailure,
	}
	result := transport.Routes(h.options.MaxBodyBytes, authhttp.LoginRateLimit(h.options.RateLimit))
	for i := range result {
		result[i].OperationID = "rbac" + result[i].OperationID
	}
	return result
}

func (h *Handler) handlePasskeyLogin(ctx context.Context, flowID string, credential []byte) (any, error) {
	tokens, ok, err := h.auth.LoginPasskey(ctx, h.options.Passkeys, flowID, credential)
	if err != nil {
		return nil, passkeyhttp.Failure(err, authFailure)
	}
	if !ok {
		return nil, passkeyhttp.Failure(passkey.ErrRejected, authFailure)
	}
	return responseFromTokens(tokens), nil
}
