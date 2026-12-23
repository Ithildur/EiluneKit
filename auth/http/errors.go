package authhttp

import (
	"context"
	"errors"

	"github.com/Ithildur/EiluneKit/auth"
	"github.com/Ithildur/EiluneKit/internal/authroute"
)

func mapAuthError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, auth.ErrServiceMisconfigured), errors.Is(err, ErrAccessTokenValidatorMissing),
		errors.Is(err, ErrAPIKeyValidatorMissing), errors.Is(err, auth.ErrTokenManagerMissing),
		errors.Is(err, auth.ErrLoginAuthenticatorMissing), errors.Is(err, auth.ErrUserIDEmpty):
		return authroute.Misconfigured()
	default:
		return authroute.MapError(ctx, err)
	}
}
