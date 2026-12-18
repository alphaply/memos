package test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type aiProviderStub struct {
	upstream     *httptest.Server
	output       atomic.Value
	mu           sync.Mutex
	systemPrompt string
	userInput    string
}

func newAIProviderStub(t *testing.T) *aiProviderStub {
	t.Helper()
	stub := &aiProviderStub{}
	stub.output.Store(`{}`)
	stub.upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			_, _ = io.WriteString(w, `{"data":[]}`)
		case "/v1/chat/completions":
			var request struct {
				Model    string
				Messages []struct{ Role, Content string }
			}
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&request))
			if len(request.Messages) == 2 {
				stub.mu.Lock()
				stub.systemPrompt = request.Messages[0].Content
				stub.userInput = request.Messages[1].Content
				stub.mu.Unlock()
			}
			output, _ := stub.output.Load().(string)
			encoded, err := json.Marshal(output)
			assert.NoError(t, err)
			_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":`+string(encoded)+`}}]}`)
		default:
			t.Errorf("unexpected provider route %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(stub.upstream.Close)
	return stub
}

func (s *aiProviderStub) setOutput(t *testing.T, output string) {
	t.Helper()
	s.output.Store(output)
}

func (s *aiProviderStub) lastRequest() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.systemPrompt, s.userInput
}

func configureTestAI(t *testing.T, inst *instance, token, endpoint string) {
	t.Helper()
	code, body := inst.do(t, http.MethodPatch, "/api/instance/settings/AI", token, map[string]any{
		"aiSetting": map[string]any{
			"providers":      []map[string]string{{"id": "p", "type": "OPENAI", "title": "test", "apiKey": "test-key", "endpoint": endpoint}},
			"textGeneration": map[string]string{"providerId": "p", "model": "text-model"},
		},
	})
	require.Equal(t, http.StatusOK, code, "%s", body)
}

func TestGenerateInsights(t *testing.T) {
	inst := bootInstance(t.Context(), t, instanceOptions{instanceURL: "http://127.0.0.1"})
	inst.createAdmin(t)
	token := inst.signIn(t)
	const path = "/api/ai:generateInsights"

	code, _ := inst.do(t, http.MethodPost, path, "", map[string]any{})
	require.Equal(t, http.StatusUnauthorized, code)
	code, body := inst.do(t, http.MethodPost, path, token, map[string]any{})
	require.Contains(t, string(body), "text generation is not configured")
	require.NotEqual(t, http.StatusOK, code)

	stub := newAIProviderStub(t)
	configureTestAI(t, inst, token, stub.upstream.URL)
	inst.createMemo(t, token, "insight-run", "今天跑步五公里，感觉很好 #运动")
	inst.createMemo(t, token, "insight-book", "读完了一本书 #阅读")
	inst.createMemo(t, token, "insight-work", "开会讨论项目 #工作")

	stub.setOutput(t, `{"overview":"这段时间的记录集中在运动与阅读。","topics":[{"title":"运动","summary":"坚持跑步。","related_memo_names":["memos/insight-run","memos/invented"]}],"reflection_questions":["下周想尝试什么运动？"]}`)
	code, body = inst.do(t, http.MethodPost, path, token, map[string]any{
		"timeRange":    "month",
		"customPrompt": "关注运动",
	})
	require.Equal(t, http.StatusOK, code, "%s", body)
	require.JSONEq(t, `{
		"overview": "这段时间的记录集中在运动与阅读。",
		"topics": [{"title": "运动", "summary": "坚持跑步。", "relatedMemoNames": ["memos/insight-run"]}],
		"reflectionQuestions": ["下周想尝试什么运动？"],
		"analyzedMemoCount": 3
	}`, string(body))
	systemPrompt, userInput := stub.lastRequest()
	require.Contains(t, systemPrompt, "Chinese")
	require.Contains(t, userInput, `"custom_prompt":"关注运动"`)
	require.Contains(t, userInput, `"name":"memos/insight-run"`)
	require.Contains(t, userInput, `"name":"memos/insight-work"`)

	code, body = inst.do(t, http.MethodPost, path, token, map[string]any{"tag": "#工作"})
	require.Equal(t, http.StatusOK, code, "%s", body)
	_, userInput = stub.lastRequest()
	require.Contains(t, userInput, `"name":"memos/insight-work"`)
	require.NotContains(t, userInput, `"name":"memos/insight-run"`)
	require.NotContains(t, userInput, `"name":"memos/insight-book"`)

	code, body = inst.do(t, http.MethodPost, path, token, map[string]any{"tag": "missing"})
	require.NotEqual(t, http.StatusOK, code)
	require.Contains(t, string(body), "no memos found")

	for _, invalid := range []map[string]any{
		{"timeRange": "year"},
		{"customPrompt": strings.Repeat("a", 501)},
		{"tag": strings.Repeat("t", 257)},
	} {
		code, _ = inst.do(t, http.MethodPost, path, token, invalid)
		require.Equal(t, http.StatusBadRequest, code)
	}
}

func TestAskMemos(t *testing.T) {
	inst := bootInstance(t.Context(), t, instanceOptions{instanceURL: "http://127.0.0.1"})
	inst.createAdmin(t)
	token := inst.signIn(t)
	const path = "/api/ai:askMemos"

	code, _ := inst.do(t, http.MethodPost, path, "", map[string]any{"question": "hi"})
	require.Equal(t, http.StatusUnauthorized, code)
	code, body := inst.do(t, http.MethodPost, path, token, map[string]any{"question": "hi"})
	require.Contains(t, string(body), "text generation is not configured")
	require.NotEqual(t, http.StatusOK, code)

	stub := newAIProviderStub(t)
	configureTestAI(t, inst, token, stub.upstream.URL)
	inst.createMemo(t, token, "ask-old", "今天坚持跑步五公里，参加半程马拉松 #运动")
	inst.createMemo(t, token, "ask-new", "今天整理了房间 #生活")
	inst.createMemo(t, token, "ask-book", "读完了一本书 #阅读")

	stub.setOutput(t, `{"answer":"你最近在坚持跑步 [memos/ask-old]。","referenced_memo_names":["memos/ask-old","memos/invented"]}`)
	code, body = inst.do(t, http.MethodPost, path, token, map[string]any{
		"question":  "我最近在坚持什么运动？",
		"timeRange": "all",
	})
	require.Equal(t, http.StatusOK, code, "%s", body)
	require.JSONEq(t, `{"answer":"你最近在坚持跑步 [memos/ask-old]。","referencedMemoNames":["memos/ask-old"]}`, string(body))
	systemPrompt, userInput := stub.lastRequest()
	require.Contains(t, systemPrompt, "Chinese")
	require.Contains(t, userInput, `"question":"我最近在坚持什么运动？"`)
	require.Contains(t, userInput, `"name":"memos/ask-old"`)

	stub.setOutput(t, `{"answer":"You have been running.","referenced_memo_names":["memos/ask-old"]}`)
	code, body = inst.do(t, http.MethodPost, path, token, map[string]any{"question": "What have I been doing?"})
	require.Equal(t, http.StatusOK, code, "%s", body)
	systemPrompt, _ = stub.lastRequest()
	require.Contains(t, systemPrompt, "English")

	code, body = inst.do(t, http.MethodPost, path, token, map[string]any{"question": "What did I read?", "tag": "missing"})
	require.NotEqual(t, http.StatusOK, code)
	require.Contains(t, string(body), "no memos found")

	for _, invalid := range []map[string]any{
		{"question": "  "},
		{"question": strings.Repeat("a", 2001)},
		{"question": "hi", "timeRange": "year"},
		{"question": "hi", "tag": strings.Repeat("t", 257)},
	} {
		code, _ = inst.do(t, http.MethodPost, path, token, invalid)
		require.Equal(t, http.StatusBadRequest, code)
	}
}
