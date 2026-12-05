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
	defaultXAIModel    = "grok-3-mini"
	aiMaxContextBytes  = 24 * 1024
	aiMaxHistoryTurns  = 10
	aiRequestTimeout   = 60 * time.Second
	aiMaxRequestLength = 64 * 1024
)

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

func xaiConfig() (apiKey, baseURL, model string) {
	apiKey = strings.TrimSpace(envOr("XAI_API_KEY", ""))
	baseURL = strings.TrimRight(strings.TrimSpace(envOr("XAI_API_BASE", defaultXAIBaseURL)), "/")
	model = strings.TrimSpace(envOr("XAI_MODEL", defaultXAIModel))
	return apiKey, baseURL, model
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
		"model":       model,
		"messages":    messages,
		"temperature": 0.3,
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

func registerAIRoutes(app core.App, e *core.ServeEvent) {
	e.Router.GET("/api/ai/status", func(re *core.RequestEvent) error {
		if _, err := requireUserSession(app, re); err != nil {
			return err
		}
		apiKey, baseURL, model := xaiConfig()
		return re.JSON(http.StatusOK, map[string]any{
			"provider":   "xai",
			"configured": apiKey != "",
			"model":      model,
			"base_url":   baseURL,
		})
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

		serverKey, baseURL, defaultModel := xaiConfig()
		apiKey := serverKey
		if apiKey == "" {
			apiKey = strings.TrimSpace(req.APIKey)
		}
		if apiKey == "" {
			return re.JSON(http.StatusBadRequest, map[string]any{
				"code":  "missing_api_key",
				"error": "XAI_API_KEY is not configured on the server; configure XAI_API_KEY or supply a session API key in the Ask Grok panel.",
			})
		}

		model := strings.TrimSpace(req.Model)
		if model == "" {
			model = defaultModel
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

		answer, usedModel, err := callXAIChatCompletion(re.Request.Context(), baseURL, apiKey, model, messages)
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
