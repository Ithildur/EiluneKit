package authhttp

import (
	"errors"
	stdhttp "net/http"

	authcore "github.com/Ithildur/EiluneKit/auth"
	authjwt "github.com/Ithildur/EiluneKit/auth/jwt"
	authstore "github.com/Ithildur/EiluneKit/auth/store"
	"github.com/Ithildur/EiluneKit/http/response"
)

const errAuthErrorCode = "auth_error"
const errAuthErrorMessage = "auth failed"
const errAuthEventCode = "auth_event_error"
const errAuthEventMessage = "auth event failed"

func writeAuthFailure(w stdhttp.ResponseWriter, err error) {
	status, code, message := authFailure(err)
	response.WriteJSONError(w, status, code, message)
}

func authFailure(err error) (int, string, string) {
	switch {
	case errors.Is(err, errMissingBearer):
		return stdhttp.StatusUnauthorized, "unauthorized", errMissingBearer.Error()
	case errors.Is(err, authcore.ErrLoginLocked), errors.Is(err, authcore.ErrLockoutCapacity), errors.Is(err, authstore.ErrSessionLimitReached):
		return stdhttp.StatusUnauthorized, "unauthorized", "invalid credentials"
	case errors.Is(err, authjwt.ErrStoreUnavailable):
		return stdhttp.StatusServiceUnavailable, "auth_unavailable", "auth is unavailable"
	case errors.Is(err, authjwt.ErrUnauthorized):
		return stdhttp.StatusUnauthorized, "unauthorized", "token invalid or expired"
	case isAuthMisconfigured(err):
		return stdhttp.StatusInternalServerError, errAuthMisconfiguredCode, errAuthMisconfiguredMessage
	default:
		return stdhttp.StatusInternalServerError, errAuthErrorCode, errAuthErrorMessage
	}
}

func isAuthMisconfigured(err error) bool {
	return errors.Is(err, authcore.ErrServiceMisconfigured) ||
		errors.Is(err, ErrAccessTokenValidatorMissing) ||
		errors.Is(err, ErrAPIKeyValidatorMissing) ||
		errors.Is(err, authcore.ErrLockoutMissing) ||
		errors.Is(err, authcore.ErrLockoutKeyRequired) ||
		errors.Is(err, authcore.ErrTokenManagerMissing) ||
		errors.Is(err, authcore.ErrLoginAuthenticatorMissing) ||
		errors.Is(err, authcore.ErrUserIDEmpty) ||
		errors.Is(err, authjwt.ErrManagerMisconfigured) ||
		errors.Is(err, authjwt.ErrUserIDRequired) ||
		errors.Is(err, authjwt.ErrSessionIDRequired)
}
