package main

import (
	"net/http"
	"strings"

	"github.com/pocketbase/pocketbase/core"
)

func guestLoginEnabled() bool {
	val := strings.ToLower(strings.TrimSpace(envOr("GUEST_LOGIN_ENABLED", "true")))
	switch val {
	case "0", "false", "no", "off":
		return false
	default:
		return true
	}
}

func guestUserEmail() string {
	if email := strings.TrimSpace(envOr("GUEST_USER_EMAIL", "")); email != "" {
		return email
	}
	return strings.TrimSpace(envOr("APP_USER_EMAIL", "demo@e.co"))
}

func registerGuestRoutes(app core.App, e *core.ServeEvent) {
	e.Router.GET("/api/auth/guest", func(re *core.RequestEvent) error {
		enabled := guestLoginEnabled()
		resp := map[string]any{"enabled": enabled}
		if enabled {
			resp["email"] = guestUserEmail()
		}
		return re.JSON(http.StatusOK, resp)
	})

	e.Router.POST("/api/auth/guest", func(re *core.RequestEvent) error {
		if !guestLoginEnabled() {
			return re.ForbiddenError("guest login is disabled", nil)
		}
		email := guestUserEmail()
		user, err := app.FindAuthRecordByEmail("users", email)
		if err != nil {
			if ensureErr := ensureAuthRecord(
				app,
				"users",
				email,
				envOr("APP_USER_PASSWORD", "demo1234"),
				envOr("APP_USER_NAME", "Guest Reader"),
			); ensureErr != nil {
				return re.InternalServerError("failed to initialize guest user", nil)
			}
			user, err = app.FindAuthRecordByEmail("users", email)
			if err != nil {
				return re.InternalServerError("guest user unavailable", nil)
			}
		}
		token, err := user.NewAuthToken()
		if err != nil {
			return re.InternalServerError("failed to issue guest token", nil)
		}
		user.IgnoreEmailVisibility(true)
		return re.JSON(http.StatusOK, map[string]any{
			"token":  token,
			"record": user.PublicExport(),
		})
	})
}
