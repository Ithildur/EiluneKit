package authhttp

import "github.com/Ithildur/EiluneKit/http/routes"

const (
	refreshCookieSecurityName = "RefreshCookie"
	csrfCookieSecurityName    = "CSRFCookie"
	csrfHeaderSecurityName    = "CSRFHeader"
)

func refreshSecurity(options Options) routes.RouteOption {
	return routes.Security(routes.SecurityRequirement{
		{
			Name:          refreshCookieSecurityName,
			Type:          routes.SecurityAPIKey,
			ParameterName: options.RefreshCookieName,
			In:            routes.ParameterCookie,
		},
		{
			Name:          csrfCookieSecurityName,
			Type:          routes.SecurityAPIKey,
			ParameterName: options.CSRFCookieName,
			In:            routes.ParameterCookie,
		},
		{
			Name:          csrfHeaderSecurityName,
			Type:          routes.SecurityAPIKey,
			ParameterName: options.CSRFHeaderName,
			In:            routes.ParameterHeader,
		},
	})
}
