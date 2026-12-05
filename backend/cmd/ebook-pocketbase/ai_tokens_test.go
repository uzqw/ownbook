package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
)

func startTestServer(t *testing.T, app core.App) string {
	t.Helper()
	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	serveEvent := &core.ServeEvent{App: app, Router: router}
	if err := app.OnServe().Trigger(serveEvent, func(e *core.ServeEvent) error { return nil }); err != nil {
		t.Fatal(err)
	}
	mux, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts.URL
}

func TestMCPPersonalTokenLifecycleAndStatelessTools(t *testing.T) {
	withStaticDir(t)
	app := newSchemaTestApp(t)

	owner, err := app.FindAuthRecordByEmail("users", "demo@e.co")
	if err != nil {
		t.Fatalf("find demo user: %v", err)
	}
	sessionToken, err := owner.NewAuthToken()
	if err != nil {
		t.Fatalf("session token: %v", err)
	}

	books, err := app.FindCollectionByNameOrId("books")
	if err != nil {
		t.Fatal(err)
	}
	book := core.NewRecord(books)
	book.Set("user", owner.Id)
	book.Set("title", "Grok Handbook")
	book.Set("author", "Builder")
	book.Set("parse_status", "completed")
	book.Set("page_count", 10)
	book.Set("current_page", 3)
	if err := app.SaveNoValidate(book); err != nil {
		t.Fatal(err)
	}

	bookmarks, err := app.FindCollectionByNameOrId("bookmarks")
	if err != nil {
		t.Fatal(err)
	}
	bm := core.NewRecord(bookmarks)
	bm.Set("book", book.Id)
	bm.Set("user", owner.Id)
	bm.Set("page_number", 3)
	bm.Set("title", "Key insight")
	bm.Set("note", "Re-read later")
	if err := app.SaveNoValidate(bm); err != nil {
		t.Fatal(err)
	}

	records, err := app.FindCollectionByNameOrId("reading_records")
	if err != nil {
		t.Fatal(err)
	}
	rr := core.NewRecord(records)
	rr.Set("book", book.Id)
	rr.Set("user", owner.Id)
	rr.Set("page_number", 3)
	rr.Set("progress", 0.3)
	rr.Set("read_seconds", 420)
	if err := app.SaveNoValidate(rr); err != nil {
		t.Fatal(err)
	}

	baseURL := startTestServer(t, app)

	// 1. Create a personal API token
	createReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/mcp-tokens", strings.NewReader(`{"name":"Grok Remote MCP"}`))
	createReq.Header.Set("Authorization", "Bearer "+sessionToken)
	createReq.Header.Set("Content-Type", "application/json")
	createResp, err := http.DefaultClient.Do(createReq)
	if err != nil {
		t.Fatal(err)
	}
	defer createResp.Body.Close()
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/mcp-tokens = %d, want 201", createResp.StatusCode)
	}
	var created struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Prefix string `json:"prefix"`
		Token  string `json:"token"`
	}
	if err := json.NewDecoder(createResp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.Token, mcpTokenPrefix) || created.ID == "" {
		t.Fatalf("unexpected token response: %+v", created)
	}

	// 2. List tokens never exposes raw token
	listReq, _ := http.NewRequest(http.MethodGet, baseURL+"/api/mcp-tokens", nil)
	listReq.Header.Set("Authorization", "Bearer "+sessionToken)
	listResp, err := http.DefaultClient.Do(listReq)
	if err != nil {
		t.Fatal(err)
	}
	defer listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/mcp-tokens = %d, want 200", listResp.StatusCode)
	}
	var listed struct {
		Items []apiTokenSummary `json:"items"`
	}
	if err := json.NewDecoder(listResp.Body).Decode(&listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 1 || listed.Items[0].Name != "Grok Remote MCP" {
		t.Fatalf("listed tokens = %+v", listed.Items)
	}

	// 3. Authenticate MCP with personal API token and test new tools
	c := newMCPClient(t, baseURL, created.Token)

	noteRes := callTool(t, c, "create_note", map[string]any{
		"book_id":     book.Id,
		"page_number": 3,
		"content":     "Summary from Grok",
	})
	if noteRes.IsError {
		t.Fatalf("create_note error: %s", toolText(t, noteRes))
	}

	notesRes := callTool(t, c, "list_notes", map[string]any{"book_id": book.Id})
	if notesRes.IsError || !strings.Contains(toolText(t, notesRes), "Summary from Grok") {
		t.Fatalf("list_notes unexpected: err=%v text=%s", notesRes.IsError, toolText(t, notesRes))
	}

	bmRes := callTool(t, c, "list_bookmarks", map[string]any{"book_id": book.Id})
	if bmRes.IsError || !strings.Contains(toolText(t, bmRes), "Key insight") {
		t.Fatalf("list_bookmarks unexpected: err=%v text=%s", bmRes.IsError, toolText(t, bmRes))
	}

	progRes := callTool(t, c, "get_reading_progress", map[string]any{"book_id": book.Id})
	if progRes.IsError || !strings.Contains(toolText(t, progRes), "Grok Handbook") {
		t.Fatalf("get_reading_progress unexpected: err=%v text=%s", progRes.IsError, toolText(t, progRes))
	}

	// 4. Stateless call without Mcp-Session-Id succeeds directly
	rawReq, _ := http.NewRequest(http.MethodPost, baseURL+"/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	rawReq.Header.Set("Authorization", "Bearer "+created.Token)
	rawReq.Header.Set("Content-Type", "application/json")
	rawReq.Header.Set("Accept", "application/json, text/event-stream")
	rawResp, err := http.DefaultClient.Do(rawReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = rawResp.Body.Close()
	if rawResp.StatusCode != http.StatusOK {
		t.Fatalf("stateless tools/list = %d, want 200", rawResp.StatusCode)
	}

	// 5. Revoke token and verify MCP rejects it
	delReq, _ := http.NewRequest(http.MethodDelete, baseURL+"/api/mcp-tokens/"+created.ID, nil)
	delReq.Header.Set("Authorization", "Bearer "+sessionToken)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = delResp.Body.Close()
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /api/mcp-tokens = %d, want 204", delResp.StatusCode)
	}

	afterReq, _ := http.NewRequest(http.MethodPost, baseURL+"/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	afterReq.Header.Set("Authorization", "Bearer "+created.Token)
	afterReq.Header.Set("Content-Type", "application/json")
	afterResp, err := http.DefaultClient.Do(afterReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = afterResp.Body.Close()
	if afterResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked token POST /mcp = %d, want 401", afterResp.StatusCode)
	}
}

func TestAskGrokChatEndpoint(t *testing.T) {
	withStaticDir(t)
	app := newSchemaTestApp(t)

	owner, err := app.FindAuthRecordByEmail("users", "demo@e.co")
	if err != nil {
		t.Fatal(err)
	}
	sessionToken, err := owner.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	books, err := app.FindCollectionByNameOrId("books")
	if err != nil {
		t.Fatal(err)
	}
	book := core.NewRecord(books)
	book.Set("user", owner.Id)
	book.Set("title", "Distributed Systems")
	book.Set("author", "A. Author")
	book.Set("parse_status", "completed")
	book.Set("page_count", 5)
	book.Set("current_page", 2)
	book.Set("toc", []tocItem{{Title: "Chapter 1: Consensus", Page: 1, Level: 1}})
	if err := app.SaveNoValidate(book); err != nil {
		t.Fatal(err)
	}

	pages, err := app.FindCollectionByNameOrId("book_pages")
	if err != nil {
		t.Fatal(err)
	}
	for p := 1; p <= 3; p++ {
		rec := core.NewRecord(pages)
		rec.Set("book", book.Id)
		rec.Set("page_number", p)
		rec.Set("text", "Raft separates leader election and log replication.")
		if err := app.SaveNoValidate(rec); err != nil {
			t.Fatal(err)
		}
	}

	var capturedAuth string
	var capturedPrompt string
	mockXAI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		capturedAuth = r.Header.Get("Authorization")
		var payload struct {
			Model    string          `json:"model"`
			Messages []aiChatMessage `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if len(payload.Messages) > 0 {
			capturedPrompt = payload.Messages[0].Content
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"grok-4.7","choices":[{"message":{"content":"Raft splits consensus into leader election and log replication [p.2]."}}]}`))
	}))
	defer mockXAI.Close()

	t.Setenv("XAI_API_BASE", mockXAI.URL)
	t.Setenv("XAI_API_KEY", "xai-test-key")
	t.Setenv("XAI_MODEL", "grok-4.7")

	baseURL := startTestServer(t, app)

	// Status endpoint reports configured=true
	statusReq, _ := http.NewRequest(http.MethodGet, baseURL+"/api/ai/status", nil)
	statusReq.Header.Set("Authorization", "Bearer "+sessionToken)
	statusResp, err := http.DefaultClient.Do(statusReq)
	if err != nil {
		t.Fatal(err)
	}
	defer statusResp.Body.Close()
	var status struct {
		Provider   string `json:"provider"`
		Configured bool   `json:"configured"`
		Model      string `json:"model"`
	}
	if err := json.NewDecoder(statusResp.Body).Decode(&status); err != nil {
		t.Fatal(err)
	}
	if status.Provider != "xai" || !status.Configured || status.Model != "grok-4.7" {
		t.Fatalf("unexpected /api/ai/status: %+v", status)
	}

	// Chat endpoint injects page context and proxies to xAI
	body, _ := json.Marshal(aiChatRequest{
		BookID:     book.Id,
		PageNumber: 2,
		Question:   "Summarize this page",
	})
	chatReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/ai/chat", bytes.NewReader(body))
	chatReq.Header.Set("Authorization", "Bearer "+sessionToken)
	chatReq.Header.Set("Content-Type", "application/json")
	chatResp, err := http.DefaultClient.Do(chatReq)
	if err != nil {
		t.Fatal(err)
	}
	defer chatResp.Body.Close()
	if chatResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/ai/chat = %d, want 200", chatResp.StatusCode)
	}
	var out aiChatResponse
	if err := json.NewDecoder(chatResp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Answer, "[p.2]") || out.Chapter != "Chapter 1: Consensus" || len(out.ContextPages) != 3 {
		t.Fatalf("unexpected chat output: %+v", out)
	}
	if capturedAuth != "Bearer xai-test-key" {
		t.Errorf("upstream Authorization = %q, want Bearer xai-test-key", capturedAuth)
	}
	if !strings.Contains(capturedPrompt, "Distributed Systems") || !strings.Contains(capturedPrompt, "Raft separates") {
		t.Errorf("system prompt missing book context: %s", capturedPrompt)
	}
}

func TestPerUserXAISettingsIsolation(t *testing.T) {
	withStaticDir(t)
	app := newSchemaTestApp(t)

	// Ensure server fallback key is empty so only per-user keys work
	t.Setenv("XAI_API_KEY", "")

	userA, err := app.FindAuthRecordByEmail("users", "demo@e.co")
	if err != nil {
		t.Fatal(err)
	}
	tokenA, err := userA.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	usersColl, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	userB := core.NewRecord(usersColl)
	userB.Set("email", "bob@e.co")
	userB.Set("name", "Bob")
	userB.SetPassword("bob123456")
	if err := app.SaveNoValidate(userB); err != nil {
		t.Fatal(err)
	}
	tokenB, err := userB.NewAuthToken()
	if err != nil {
		t.Fatal(err)
	}

	books, err := app.FindCollectionByNameOrId("books")
	if err != nil {
		t.Fatal(err)
	}
	bookA := core.NewRecord(books)
	bookA.Set("user", userA.Id)
	bookA.Set("title", "Book A")
	bookA.Set("parse_status", "completed")
	bookA.Set("page_count", 1)
	if err := app.SaveNoValidate(bookA); err != nil {
		t.Fatal(err)
	}
	bookB := core.NewRecord(books)
	bookB.Set("user", userB.Id)
	bookB.Set("title", "Book B")
	bookB.Set("parse_status", "completed")
	bookB.Set("page_count", 1)
	if err := app.SaveNoValidate(bookB); err != nil {
		t.Fatal(err)
	}

	var seenAuth, seenModel string
	mockXAI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		if r.URL.Path == "/models" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"grok-4.7"},{"id":"grok-4.20-non-reasoning"},{"id":"grok-imagine-image"}]}`))
			return
		}
		var payload struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		seenModel = payload.Model
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"grok-4.7","choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer mockXAI.Close()

	baseURL := startTestServer(t, app)

	// User A saves personal xAI key + custom model + base URL
	putReq, _ := http.NewRequest(http.MethodPut, baseURL+"/api/ai/settings",
		strings.NewReader(`{"api_key":"xai-secret-user-a-9999","model":"grok-4.7","base_url":"`+mockXAI.URL+`"}`))
	putReq.Header.Set("Authorization", "Bearer "+tokenA)
	putReq.Header.Set("Content-Type", "application/json")
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatal(err)
	}
	defer putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/ai/settings = %d, want 200", putResp.StatusCode)
	}
	var settingsA struct {
		Configured bool   `json:"configured"`
		Source     string `json:"source"`
		HasUserKey bool   `json:"has_user_key"`
		KeyPreview string `json:"key_preview"`
		Model      string `json:"model"`
	}
	if err := json.NewDecoder(putResp.Body).Decode(&settingsA); err != nil {
		t.Fatal(err)
	}
	if !settingsA.Configured || settingsA.Source != "user" || !settingsA.HasUserKey || settingsA.Model != "grok-4.7" {
		t.Fatalf("unexpected settingsA: %+v", settingsA)
	}
	if strings.Contains(settingsA.KeyPreview, "secret-user-a") {
		t.Fatalf("key_preview must be masked, got %q", settingsA.KeyPreview)
	}

	// User A live model discovery filters out image models
	modelsReq, _ := http.NewRequest(http.MethodGet, baseURL+"/api/ai/models", nil)
	modelsReq.Header.Set("Authorization", "Bearer "+tokenA)
	modelsResp, err := http.DefaultClient.Do(modelsReq)
	if err != nil {
		t.Fatal(err)
	}
	defer modelsResp.Body.Close()
	var modelsOut struct {
		Models []string `json:"models"`
		Live   bool     `json:"live"`
	}
	if err := json.NewDecoder(modelsResp.Body).Decode(&modelsOut); err != nil {
		t.Fatal(err)
	}
	if !modelsOut.Live || len(modelsOut.Models) != 2 || modelsOut.Models[0] != "grok-4.7" {
		t.Fatalf("unexpected /api/ai/models: %+v", modelsOut)
	}

	// User B must NOT see or use User A's key
	getBReq, _ := http.NewRequest(http.MethodGet, baseURL+"/api/ai/settings", nil)
	getBReq.Header.Set("Authorization", "Bearer "+tokenB)
	getBResp, err := http.DefaultClient.Do(getBReq)
	if err != nil {
		t.Fatal(err)
	}
	defer getBResp.Body.Close()
	var settingsB struct {
		Configured bool   `json:"configured"`
		HasUserKey bool   `json:"has_user_key"`
		Source     string `json:"source"`
	}
	if err := json.NewDecoder(getBResp.Body).Decode(&settingsB); err != nil {
		t.Fatal(err)
	}
	if settingsB.Configured || settingsB.HasUserKey || settingsB.Source != "none" {
		t.Fatalf("user B leaked user A settings: %+v", settingsB)
	}

	// User A chat uses User A's saved key and model
	chatBody, _ := json.Marshal(aiChatRequest{BookID: bookA.Id, PageNumber: 1, Question: "Hi"})
	chatAReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/ai/chat", bytes.NewReader(chatBody))
	chatAReq.Header.Set("Authorization", "Bearer "+tokenA)
	chatAReq.Header.Set("Content-Type", "application/json")
	chatAResp, err := http.DefaultClient.Do(chatAReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = chatAResp.Body.Close()
	if chatAResp.StatusCode != http.StatusOK || seenAuth != "Bearer xai-secret-user-a-9999" || seenModel != "grok-4.7" {
		t.Fatalf("user A chat mismatch: status=%d auth=%q model=%q", chatAResp.StatusCode, seenAuth, seenModel)
	}

	// User B chat fails with 400 missing_api_key
	chatBodyB, _ := json.Marshal(aiChatRequest{BookID: bookB.Id, PageNumber: 1, Question: "Hi"})
	chatBReq, _ := http.NewRequest(http.MethodPost, baseURL+"/api/ai/chat", bytes.NewReader(chatBodyB))
	chatBReq.Header.Set("Authorization", "Bearer "+tokenB)
	chatBReq.Header.Set("Content-Type", "application/json")
	chatBResp, err := http.DefaultClient.Do(chatBReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = chatBResp.Body.Close()
	if chatBResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("user B chat without key = %d, want 400", chatBResp.StatusCode)
	}

	// User A clears settings
	delReq, _ := http.NewRequest(http.MethodDelete, baseURL+"/api/ai/settings", nil)
	delReq.Header.Set("Authorization", "Bearer "+tokenA)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = delResp.Body.Close()
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /api/ai/settings = %d, want 204", delResp.StatusCode)
	}
}

func TestGuestLoginEndpoint(t *testing.T) {
	withStaticDir(t)
	app := newSchemaTestApp(t)
	baseURL := startTestServer(t, app)

	// Enabled by default
	resp, err := http.Get(baseURL + "/api/auth/guest")
	if err != nil {
		t.Fatal(err)
	}
	var status struct {
		Enabled bool   `json:"enabled"`
		Email   string `json:"email"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if !status.Enabled || status.Email != "demo@e.co" {
		t.Fatalf("GET /api/auth/guest = %+v", status)
	}

	// POST issues a valid PocketBase auth token
	postResp, err := http.Post(baseURL+"/api/auth/guest", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	if postResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/auth/guest = %d, want 200", postResp.StatusCode)
	}
	var authOut struct {
		Token  string         `json:"token"`
		Record map[string]any `json:"record"`
	}
	if err := json.NewDecoder(postResp.Body).Decode(&authOut); err != nil {
		t.Fatal(err)
	}
	_ = postResp.Body.Close()
	if authOut.Token == "" || authOut.Record["email"] != "demo@e.co" {
		t.Fatalf("unexpected guest login payload: %+v", authOut)
	}

	// Token works on authenticated endpoint
	aiReq, _ := http.NewRequest(http.MethodGet, baseURL+"/api/ai/status", nil)
	aiReq.Header.Set("Authorization", "Bearer "+authOut.Token)
	aiResp, err := http.DefaultClient.Do(aiReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = aiResp.Body.Close()
	if aiResp.StatusCode != http.StatusOK {
		t.Fatalf("guest token GET /api/ai/status = %d, want 200", aiResp.StatusCode)
	}

	// Disabled when GUEST_LOGIN_ENABLED=false
	t.Setenv("GUEST_LOGIN_ENABLED", "false")
	disResp, err := http.Post(baseURL+"/api/auth/guest", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = disResp.Body.Close()
	if disResp.StatusCode != http.StatusForbidden {
		t.Fatalf("disabled POST /api/auth/guest = %d, want 403", disResp.StatusCode)
	}
}
