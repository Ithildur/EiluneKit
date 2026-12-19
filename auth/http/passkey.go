package authhttp

import (
	"context"

	authjwt "github.com/Ithildur/EiluneKit/auth/jwt"
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/EiluneKit/internal/passkeyhttp"
)

func (h *Handler) passkeyRoutes() []routes.Route {
	transport := passkeyhttp.Handler{
		Service:      h.options.Passkeys,
		Authenticate: bearerMiddleware(h.validator, false),
		AuthenticateRegistration: func(ctx context.Context, header string) (context.Context, error) {
			return bearerContext(ctx, h.validator, header)
		},
		UserID: func(ctx context.Context) (string, bool) {
			claims, ok := authjwt.ClaimsFromContext(ctx)
			return claims.Subject, ok
		},
		Login:       h.handlePasskeyLogin,
		AuthFailure: authFailure,
	}
	result := transport.Routes(h.options.MaxBodyBytes, LoginRateLimit(h.options.RateLimit))
	for i := range result {
		result[i].OperationID = "auth" + result[i].OperationID
	}
	return result
}

func (h *Handler) handlePasskeyLogin(ctx context.Context, flowID string, credential []byte) (any, error) {
	tokens, sessionOnly, err := h.service.LoginPasskey(ctx, h.options.Passkeys, flowID, credential)
	if err != nil {
		return nil, passkeyhttp.Failure(err, authFailure)
	}
	return h.completeLogin(ctx, tokens, "", sessionOnly)
}
