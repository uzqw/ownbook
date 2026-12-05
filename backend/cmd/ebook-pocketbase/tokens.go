package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

const mcpTokenPrefix = "obk_"

func hashAPIToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func generateAPIToken() (raw, prefix, hash string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", "", err
	}
	raw = mcpTokenPrefix + hex.EncodeToString(buf)
	prefix = raw[:len(mcpTokenPrefix)+8]
	hash = hashAPIToken(raw)
	return raw, prefix, hash, nil
}

// authenticateMCPRequest accepts either a long-lived ownbook API token
// ("obk_...") or a standard PocketBase user auth token.
func authenticateMCPRequest(app core.App, token string) (*core.Record, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errors.New("missing auth token")
	}
	if strings.HasPrefix(token, mcpTokenPrefix) {
		rec, err := app.FindFirstRecordByFilter("api_tokens", "token_hash = {:hash}",
			dbx.Params{"hash": hashAPIToken(token)})
		if err != nil {
			return nil, errors.New("invalid api token")
		}
		user, err := app.FindRecordById("users", rec.GetString("user"))
		if err != nil {
			return nil, errors.New("token user not found")
		}
		rec.Set("last_used_at", time.Now().UTC())
		_ = app.SaveNoValidate(rec)
		return user, nil
	}
	return app.FindAuthRecordByToken(token, core.TokenTypeAuth)
}

func requireUserSession(app core.App, re *core.RequestEvent) (*core.Record, error) {
	token := authTokenFromRequest(re)
	if token == "" {
		return nil, re.UnauthorizedError("missing auth token", nil)
	}
	user, err := app.FindAuthRecordByToken(token, core.TokenTypeAuth)
	if err != nil {
		return nil, re.UnauthorizedError("invalid auth token", nil)
	}
	return user, nil
}

type apiTokenSummary struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Prefix     string `json:"prefix"`
	LastUsedAt string `json:"last_used_at"`
	Created    string `json:"created"`
}

func registerTokenRoutes(app core.App, e *core.ServeEvent) {
	e.Router.GET("/api/mcp-tokens", func(re *core.RequestEvent) error {
		user, err := requireUserSession(app, re)
		if err != nil {
			return err
		}
		records, err := app.FindRecordsByFilter("api_tokens", "user = {:user}", "-created", 0, 0,
			dbx.Params{"user": user.Id})
		if err != nil {
			return re.InternalServerError(err.Error(), nil)
		}
		items := make([]apiTokenSummary, 0, len(records))
		for _, rec := range records {
			items = append(items, apiTokenSummary{
				ID:         rec.Id,
				Name:       rec.GetString("name"),
				Prefix:     rec.GetString("prefix"),
				LastUsedAt: rec.GetString("last_used_at"),
				Created:    rec.GetString("created"),
			})
		}
		return re.JSON(http.StatusOK, map[string]any{"items": items})
	})

	e.Router.POST("/api/mcp-tokens", func(re *core.RequestEvent) error {
		user, err := requireUserSession(app, re)
		if err != nil {
			return err
		}
		var payload struct {
			Name string `json:"name"`
		}
		if re.Request.Body != nil {
			_ = json.NewDecoder(http.MaxBytesReader(re.Response, re.Request.Body, 4096)).Decode(&payload)
		}
		name := strings.TrimSpace(payload.Name)
		if name == "" {
			name = "MCP Token"
		}
		if len(name) > 100 {
			name = name[:100]
		}

		collection, err := app.FindCollectionByNameOrId("api_tokens")
		if err != nil {
			return re.InternalServerError(err.Error(), nil)
		}
		raw, prefix, hash, err := generateAPIToken()
		if err != nil {
			return re.InternalServerError(err.Error(), nil)
		}
		rec := core.NewRecord(collection)
		rec.Set("user", user.Id)
		rec.Set("name", name)
		rec.Set("prefix", prefix)
		rec.Set("token_hash", hash)
		if err := app.Save(rec); err != nil {
			return re.InternalServerError(err.Error(), nil)
		}
		return re.JSON(http.StatusCreated, map[string]any{
			"id":      rec.Id,
			"name":    rec.GetString("name"),
			"prefix":  rec.GetString("prefix"),
			"created": rec.GetString("created"),
			"token":   raw,
		})
	})

	e.Router.DELETE("/api/mcp-tokens/{id}", func(re *core.RequestEvent) error {
		user, err := requireUserSession(app, re)
		if err != nil {
			return err
		}
		rec, err := app.FindFirstRecordByFilter("api_tokens", "id = {:id} && user = {:user}",
			dbx.Params{"id": re.Request.PathValue("id"), "user": user.Id})
		if err != nil {
			return re.NotFoundError("token not found", nil)
		}
		if err := app.Delete(rec); err != nil {
			return re.InternalServerError(err.Error(), nil)
		}
		return re.NoContent(http.StatusNoContent)
	})
}
