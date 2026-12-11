package tenantv1

import (
	"context"
	"net/http"

	"github.com/FlyTOmeLight/server-go/constants"
	serrors "github.com/FlyTOmeLight/server-go/errors"
	core "github.com/FlyTOmeLight/server-go/pkg"
)

// PublishAuthorizationContext copies verified identity and optional scope from the
// request context onto Gin keys. Tenant and project IDs come only from successful
// authorization, never directly from URL parameters or request headers.
func PublishAuthorizationContext(c *core.Context, r *http.Request) {
	principal, ok := PrincipalFromContext(r.Context())
	if !ok || principal == nil {
		return
	}
	c.Set(constants.KeyUserID, principal.ID)
	auth, ok := AuthorizationFromContext(r.Context())
	if !ok || auth == nil {
		return
	}
	if auth.TenantID != nil {
		c.Set(constants.KeyTenantID, *auth.TenantID)
	}
	if auth.ProjectID != nil {
		c.Set(constants.KeyProjectID, *auth.ProjectID)
	}
}

// MiddlewareAuthorization validates identity and the selected scope before running
// later handlers. The scope combines the route's tid and pid path parameters with
// the x-forge-tenant-id and x-forge-project-id headers; a dimension present in
// both must agree. Without a Scope callback it reads the tid and pid path
// parameters. Failures abort through server-go/errors with flat API error JSON.
func MiddlewareAuthorization(config AuthorizationConfig) core.HandlerFunc {
	return func(c *core.Context) {
		requestConfig := config
		if requestConfig.Scope == nil {
			requestConfig.Scope = func(*http.Request) (Scope, error) {
				var scope Scope
				if tid, ok := c.Params.Get("tid"); ok {
					scope.TenantID = &tid
				}
				if pid, ok := c.Params.Get("pid"); ok {
					scope.ProjectID = &pid
				}
				return scope, nil
			}
		}
		result, err := requestConfig.authorize(c.Request)
		if err != nil {
			status, code, message := authorizationFailure(err)
			serrors.AbortWithError(c, serrors.NewError(status, code, message))
			return
		}
		ctx := WithPrincipal(c.Request.Context(), result.Principal)
		ctx = context.WithValue(ctx, authorizationKey{}, result)
		c.Request = c.Request.WithContext(ctx)
		PublishAuthorizationContext(c, c.Request)
		c.Next()
	}
}

// MiddlewareIdentity resolves the caller through forge-tenant and publishes the principal
// on both Gin keys and the request context. It is the Gin form of Identity; both share
// RequestProof and the error mapping, and failures abort through server-go/errors.
func MiddlewareIdentity(client *Client) core.HandlerFunc {
	return func(c *core.Context) {
		proof, err := RequestProof(c.Request, DefaultSessionCookie)
		if err == nil {
			var principal *Principal
			if principal, err = client.ResolveIdentity(c.Request.Context(), proof); err == nil {
				c.Request = c.Request.WithContext(WithPrincipal(c.Request.Context(), principal))
				c.Set(constants.KeyUserID, principal.ID)
				c.Next()
				return
			}
		}
		status, code := IdentityFailure(err)
		serrors.AbortWithError(c, serrors.NewError(status, code, IdentityErrorMessage(err)))
	}
}
