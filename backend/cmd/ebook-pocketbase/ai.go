package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

const (
	defaultXAIBaseURL  = "https://api.x.ai/v1"
	defaultXAIModel    = "grok-4.7"
	aiMaxContextBytes  = 24 * 1024
	aiMaxHistoryTurns  = 10
	aiRequestTimeout   = 60 * time.Second
	aiMaxRequestLength = 64 * 1024
)

var defaultXAIModelPresets = []string{
	"grok-4.7",
	"grok-4.20-non-reasoning",
	"grok-4.20-reasoning",
	"grok-4.20-multi-agent-0309",
}

type aiChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type aiChatRequest struct {
	BookID       string          `json:"book_id"`
	PageNumber   int             `json:"page_number"`
	Question     string          `json:"question"`
	SelectedText string          `json:"selected_text,omitempty"`
	History      []aiChatMessage `json:"history,omitempty"`
	APIKey       string          `json:"api_key,omitempty"`
	Model        string          `json:"model,omitempty"`
}

type aiChatResponse struct {
	Answer       string `json:"answer"`
	Model        string `json:"model"`
	ContextPages []int  `json:"context_pages"`
	Chapter      string `json:"chapter,omitempty"`
}

type resolvedAIConfig struct {
	apiKey                   string
	baseURL                  string
	model                    string
	source                   string
	hasUserKey               bool
	keyPreview               string
	serverFallbackConfigured bool
}

func xaiServerConfig() (apiKey, baseURL, model string) {
	apiKey = strings.TrimSpace(envOr("XAI_API_KEY", ""))
	baseURL = strings.TrimRight(strings.TrimSpace(envOr("XAI_API_BASE", defaultXAIBaseURL)), "/")
	model = strings.TrimSpace(envOr("XAI_MODEL", defaultXAIModel))
	return apiKey, baseURL, model
}

func maskAPIKey(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if len(raw) <= 8 {
		return raw[:2] + "••••"
	}
	return raw[:6] + "••••" + raw[len(raw)-4:]
}

func resolveUserAIConfig(app core.App, userID string) resolvedAIConfig {
	serverKey, serverBase, serverModel := xaiServerConfig()
	cfg := resolvedAIConfig{
		apiKey:                   serverKey,
		baseURL:                  serverBase,
		model:                    serverModel,
		source:                   "none",
		serverFallbackConfigured: serverKey != "",
	}
	if serverKey != "" {
		cfg.source = "server"
	}

	rec, err := app.FindFirstRecordByFilter("user_ai_settings", "user = {:user}",
		dbx.Params{"user": userID})
	if err != nil || rec == nil {
		return cfg
	}

	if userKey := strings.TrimSpace(rec.GetString("xai_api_key")); userKey != "" {
		cfg.apiKey = userKey
		cfg.hasUserKey = true
		cfg.keyPreview = maskAPIKey(userKey)
		cfg.source = "user"
	}
	if userModel := strings.TrimSpace(rec.GetString("xai_model")); userModel != "" {
		cfg.model = userModel
	}
	if userBase := strings.TrimRight(strings.TrimSpace(rec.GetString("xai_api_base")), "/"); userBase != "" {
		cfg.baseURL = userBase
	}
	return cfg
}

func aiStatusPayload(cfg resolvedAIConfig) map[string]any {
	return map[string]any{
		"provider":                   "xai",
		"configured":                 cfg.apiKey != "",
		"source":                     cfg.source,
		"has_user_key":               cfg.hasUserKey,
		"key_preview":                cfg.keyPreview,
		"model":                      cfg.model,
		"base_url":                   cfg.baseURL,
		"server_fallback_configured": cfg.serverFallbackConfigured,
	}
}

func currentChapterTitle(book *core.Record, pageNumber int) string {
	var items []tocItem
	if raw, err := json.Marshal(book.GetRaw("toc")); err == nil {
		_ = json.Unmarshal(raw, &items)
	}
	flat := flattenTOC(items)
	title := ""
	for _, item := range flat {
		if item.Page > 0 && item.Page <= pageNumber {
			title = item.Title
		}
	}
	return title
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := s[:maxBytes]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut + "\n[truncated]"
}

func loadAIContextPages(app core.App, book *core.Record, pageNumber int) (string, []int, error) {
	pageCount := book.GetInt("page_count")
	if pageNumber < 1 {
		pageNumber = 1
	}
	if pageCount > 0 && pageNumber > pageCount {
		pageNumber = pageCount
	}
	from := pageNumber - 1
	if from < 1 {
		from = 1
	}
	to := pageNumber + 1
	if pageCount > 0 && to > pageCount {
		to = pageCount
	}

	records, err := app.FindRecordsByFilter("book_pages",
		"book = {:book} && page_number >= {:from} && page_number <= {:to}",
		"page_number", 0, 0,
		dbx.Params{"book": book.Id, "from": from, "to": to})
	if err != nil {
		return "", nil, err
	}
	var b strings.Builder
	pages := make([]int, 0, len(records))
	for i, rec := range records {
		pn := rec.GetInt("page_number")
		pages = append(pages, pn)
		if i > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "--- p.%d ---\n%s", pn, strings.TrimSpace(rec.GetString("text")))
	}
	return truncateUTF8(b.String(), aiMaxContextBytes), pages, nil
}

func callXAIChatCompletion(ctx context.Context, baseURL, apiKey, model string, messages []aiChatMessage) (string, string, error) {
	reqBody := map[string]any{
		"model":    model,
		"messages": messages,
	}
	encoded, err := json.Marshal(reqBody)
	if err != nil {
		return "", "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(encoded))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	client := &http.Client{Timeout: aiRequestTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("request xAI API: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if err != nil {
		return "", "", fmt.Errorf("read xAI API response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errResp struct {
			Error any `json:"error"`
		}
		if json.Unmarshal(bodyBytes, &errResp) == nil && errResp.Error != nil {
			return "", "", fmt.Errorf("xAI API (%d): %v", resp.StatusCode, errResp.Error)
		}
		return "", "", fmt.Errorf("xAI API (%d): %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}

	var parsed struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(bodyBytes, &parsed); err != nil {
		return "", "", fmt.Errorf("decode xAI API response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return "", "", fmt.Errorf("xAI API returned no choices")
	}
	usedModel := parsed.Model
	if usedModel == "" {
		usedModel = model
	}
	return strings.TrimSpace(parsed.Choices[0].Message.Content), usedModel, nil
}

func fetchXAIModels(ctx context.Context, baseURL, apiKey string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request xAI models: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return nil, fmt.Errorf("read xAI models response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("xAI models API (%d): %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}

	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(bodyBytes, &parsed); err != nil {
		return nil, fmt.Errorf("decode xAI models response: %w", err)
	}
	seen := make(map[string]struct{}, len(parsed.Data))
	models := make([]string, 0, len(parsed.Data))
	for _, item := range parsed.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" || strings.Contains(id, "imagine") || strings.Contains(id, "image") || strings.Contains(id, "video") {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		models = append(models, id)
	}
	return models, nil
}

func registerAIRoutes(app core.App, e *core.ServeEvent) {
	statusHandler := func(re *core.RequestEvent) error {
		user, err := requireUserSession(app, re)
		if err != nil {
			return err
		}
		return re.JSON(http.StatusOK, aiStatusPayload(resolveUserAIConfig(app, user.Id)))
	}

	e.Router.GET("/api/ai/status", statusHandler)
	e.Router.GET("/api/ai/settings", statusHandler)

	e.Router.GET("/api/ai/models", func(re *core.RequestEvent) error {
		user, err := requireUserSession(app, re)
		if err != nil {
			return err
		}
		cfg := resolveUserAIConfig(app, user.Id)
		if cfg.apiKey == "" {
			return re.JSON(http.StatusOK, map[string]any{
				"models": defaultXAIModelPresets,
				"live":   false,
			})
		}
		models, err := fetchXAIModels(re.Request.Context(), cfg.baseURL, cfg.apiKey)
		if err != nil || len(models) == 0 {
			return re.JSON(http.StatusOK, map[string]any{
				"models": defaultXAIModelPresets,
				"live":   false,
				"warning": func() string {
					if err != nil {
						return err.Error()
					}
					return ""
				}(),
			})
		}
		return re.JSON(http.StatusOK, map[string]any{
			"models": models,
			"live":   true,
		})
	})

	e.Router.PUT("/api/ai/settings", func(re *core.RequestEvent) error {
		user, err := requireUserSession(app, re)
		if err != nil {
			return err
		}
		var payload struct {
			APIKey   string `json:"api_key"`
			ClearKey bool   `json:"clear_key"`
			Model    string `json:"model"`
			BaseURL  string `json:"base_url"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(re.Response, re.Request.Body, 8192)).Decode(&payload); err != nil {
			return re.BadRequestError("invalid JSON request body", nil)
		}

		rec, err := app.FindFirstRecordByFilter("user_ai_settings", "user = {:user}",
			dbx.Params{"user": user.Id})
		if err != nil {
			collection, cErr := app.FindCollectionByNameOrId("user_ai_settings")
			if cErr != nil {
				return re.InternalServerError(cErr.Error(), nil)
			}
			rec = core.NewRecord(collection)
			rec.Set("user", user.Id)
		}

		if payload.ClearKey {
			rec.Set("xai_api_key", "")
		} else if trimmedKey := strings.TrimSpace(payload.APIKey); trimmedKey != "" {
			if len(trimmedKey) > 512 {
				return re.BadRequestError("api_key is too long", nil)
			}
			rec.Set("xai_api_key", trimmedKey)
		}
		if model := strings.TrimSpace(payload.Model); model != "" {
			if len(model) > 120 {
				return re.BadRequestError("model is too long", nil)
			}
			rec.Set("xai_model", model)
		}
		if base := strings.TrimRight(strings.TrimSpace(payload.BaseURL), "/"); base != "" {
			if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
				return re.BadRequestError("base_url must start with http:// or https://", nil)
			}
			if len(base) > 255 {
				return re.BadRequestError("base_url is too long", nil)
			}
			rec.Set("xai_api_base", base)
		}

		if err := app.Save(rec); err != nil {
			return re.InternalServerError(err.Error(), nil)
		}
		return re.JSON(http.StatusOK, aiStatusPayload(resolveUserAIConfig(app, user.Id)))
	})

	e.Router.DELETE("/api/ai/settings", func(re *core.RequestEvent) error {
		user, err := requireUserSession(app, re)
		if err != nil {
			return err
		}
		rec, err := app.FindFirstRecordByFilter("user_ai_settings", "user = {:user}",
			dbx.Params{"user": user.Id})
		if err == nil && rec != nil {
			if err := app.Delete(rec); err != nil {
				return re.InternalServerError(err.Error(), nil)
			}
		}
		return re.NoContent(http.StatusNoContent)
	})

	e.Router.POST("/api/ai/chat", func(re *core.RequestEvent) error {
		user, err := requireUserSession(app, re)
		if err != nil {
			return err
		}
		var req aiChatRequest
		if err := json.NewDecoder(http.MaxBytesReader(re.Response, re.Request.Body, aiMaxRequestLength)).Decode(&req); err != nil {
			return re.BadRequestError("invalid JSON request body", nil)
		}
		req.BookID = strings.TrimSpace(req.BookID)
		req.Question = strings.TrimSpace(req.Question)
		if req.BookID == "" || req.Question == "" {
			return re.BadRequestError("book_id and question are required", nil)
		}

		book, err := app.FindFirstRecordByFilter("books", "id = {:id} && user = {:user}",
			dbx.Params{"id": req.BookID, "user": user.Id})
		if err != nil {
			return re.NotFoundError("book not found", nil)
		}

		cfg := resolveUserAIConfig(app, user.Id)
		apiKey := cfg.apiKey
		if !cfg.hasUserKey && strings.TrimSpace(req.APIKey) != "" {
			apiKey = strings.TrimSpace(req.APIKey)
		}
		if apiKey == "" {
			return re.JSON(http.StatusBadRequest, map[string]any{
				"code":  "missing_api_key",
				"error": "No xAI API key is configured for your account. Save your personal xAI API key in AI & MCP settings or enter it in the Ask Grok panel.",
			})
		}

		model := strings.TrimSpace(req.Model)
		if model == "" {
			model = cfg.model
		}

		pageNumber := req.PageNumber
		if pageNumber < 1 {
			pageNumber = max(1, book.GetInt("current_page"))
		}
		contextText, contextPages, err := loadAIContextPages(app, book, pageNumber)
		if err != nil {
			return re.InternalServerError(err.Error(), nil)
		}
		chapter := currentChapterTitle(book, pageNumber)

		var sys strings.Builder
		sys.WriteString("You are Grok, an intelligent reading companion embedded inside ownbook (a self-hosted ebook reader). ")
		sys.WriteString("Answer clearly and concisely based on the provided book excerpt. ")
		sys.WriteString("Cite page numbers like [p.N] when referencing passages, and reply in the same language as the user's question.\n\n")
		fmt.Fprintf(&sys, "Book: %s", book.GetString("title"))
		if author := strings.TrimSpace(book.GetString("author")); author != "" {
			fmt.Fprintf(&sys, " by %s", author)
		}
		fmt.Fprintf(&sys, "\nCurrent page: %d", pageNumber)
		if chapter != "" {
			fmt.Fprintf(&sys, "\nCurrent chapter: %s", chapter)
		}
		if selected := strings.TrimSpace(req.SelectedText); selected != "" {
			fmt.Fprintf(&sys, "\nHighlighted passage:\n%s", truncateUTF8(selected, 4096))
		}
		if contextText != "" {
			fmt.Fprintf(&sys, "\n\nBook excerpt around the current page:\n%s", contextText)
		} else {
			sys.WriteString("\n\n(No extracted text is available for this page; it may be scanned or still parsing.)")
		}

		messages := make([]aiChatMessage, 0, aiMaxHistoryTurns+2)
		messages = append(messages, aiChatMessage{Role: "system", Content: sys.String()})

		history := req.History
		if len(history) > aiMaxHistoryTurns {
			history = history[len(history)-aiMaxHistoryTurns:]
		}
		for _, msg := range history {
			role := strings.TrimSpace(msg.Role)
			content := strings.TrimSpace(msg.Content)
			if (role == "user" || role == "assistant") && content != "" {
				messages = append(messages, aiChatMessage{
					Role:    role,
					Content: truncateUTF8(content, 4096),
				})
			}
		}
		messages = append(messages, aiChatMessage{Role: "user", Content: req.Question})

		answer, usedModel, err := callXAIChatCompletion(re.Request.Context(), cfg.baseURL, apiKey, model, messages)
		if err != nil {
			return re.JSON(http.StatusBadGateway, map[string]any{
				"error": err.Error(),
			})
		}

		return re.JSON(http.StatusOK, aiChatResponse{
			Answer:       answer,
			Model:        usedModel,
			ContextPages: contextPages,
			Chapter:      chapter,
		})
	})
}
