package appmiddleware

import (
	"context"
	"crypto/sha256"
	"net/http"
	"strings"

	"gemini-wrapper/model"

	"github.com/labstack/echo/v5"
)

type AuthConfig struct {
	APIKey string
}

type authScope struct{}

func ReuseScope(ctx context.Context) ([32]byte, bool) {
	scope, ok := ctx.Value(authScope{}).([32]byte)
	return scope, ok
}

func RequireBearerAuth(cfg AuthConfig) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			if cfg.APIKey == "" {
				return next(c)
			}

			authorization := c.Request().Header.Get("Authorization")
			parts := strings.SplitN(authorization, " ", 2)
			if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || strings.TrimSpace(parts[1]) != cfg.APIKey {
				return c.JSON(http.StatusUnauthorized, model.OpenAIErrorResponse{Error: model.OpenAIError{
					Message: "Incorrect API key provided",
					Type:    "invalid_request_error",
					Code:    "invalid_api_key",
				}})
			}

			c.SetRequest(c.Request().WithContext(context.WithValue(c.Request().Context(), authScope{}, sha256.Sum256([]byte(cfg.APIKey)))))
			return next(c)
		}
	}
}
