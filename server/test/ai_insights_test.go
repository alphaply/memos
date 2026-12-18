package test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apipb "github.com/usememos/memos/proto/gen/api"
	"github.com/usememos/memos/proto/gen/api/apiconnect"
)

type aiProviderStub struct {
	upstream     *httptest.Server
	output       atomic.Value
	mu           sync.Mutex
	systemPrompt string
	userInput    string
	streamChunks []string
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
				Stream   bool
				Messages []struct{ Role, Content string }
			}
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&request))
			if len(request.Messages) == 2 {
				stub.mu.Lock()
				stub.systemPrompt = request.Messages[0].Content
				stub.userInput = request.Messages[1].Content
				stub.mu.Unlock()
			}
			if request.Stream {
				w.Header().Set("Content-Type", "text/event-stream")
				stub.mu.Lock()
				chunks := append([]string(nil), stub.streamChunks...)
				stub.mu.Unlock()
				for _, chunk := range chunks {
					encodedChunk, err := json.Marshal(map[string]any{
						"id":      "chatcmpl-test",
						"object":  "chat.completion.chunk",
						"created": 1,
						"model":   request.Model,
						"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": chunk}, "finish_reason": nil}},
					})
					assert.NoError(t, err)
					_, _ = fmt.Fprintf(w, "data: %s\n\n", encodedChunk)
				}
				_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl-test\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"text-model\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
				_, _ = io.WriteString(w, "data: [DONE]\n\n")
				return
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

func (s *aiProviderStub) setStreamOutput(t *testing.T, chunks ...string) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.streamChunks = chunks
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
	var insightsResponse struct {
		Overview            string   `json:"overview"`
		ReflectionQuestions []string `json:"reflectionQuestions"`
		AnalyzedMemoCount   int32    `json:"analyzedMemoCount"`
		Topics              []struct {
			Title            string   `json:"title"`
			Summary          string   `json:"summary"`
			RelatedMemoNames []string `json:"relatedMemoNames"`
		} `json:"topics"`
		ReferencedMemos []struct {
			Name       string `json:"name"`
			Snippet    string `json:"snippet"`
			CreateTime string `json:"createTime"`
		} `json:"referencedMemos"`
	}
	require.NoError(t, json.Unmarshal(body, &insightsResponse))
	require.Equal(t, "这段时间的记录集中在运动与阅读。", insightsResponse.Overview)
	require.Equal(t, []string{"下周想尝试什么运动？"}, insightsResponse.ReflectionQuestions)
	require.Equal(t, int32(3), insightsResponse.AnalyzedMemoCount)
	require.Len(t, insightsResponse.Topics, 1)
	require.Equal(t, "运动", insightsResponse.Topics[0].Title)
	require.Equal(t, "坚持跑步。", insightsResponse.Topics[0].Summary)
	require.Equal(t, []string{"memos/insight-run"}, insightsResponse.Topics[0].RelatedMemoNames)
	require.Len(t, insightsResponse.ReferencedMemos, 1)
	require.Equal(t, "memos/insight-run", insightsResponse.ReferencedMemos[0].Name)
	require.Equal(t, "今天跑步五公里，感觉很好 #运动", insightsResponse.ReferencedMemos[0].Snippet)
	require.Regexp(t, `^\d{4}-\d{2}-\d{2}$`, insightsResponse.ReferencedMemos[0].CreateTime)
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
	var askResponse struct {
		Answer              string   `json:"answer"`
		ReferencedMemoNames []string `json:"referencedMemoNames"`
		ReferencedMemos     []struct {
			Name       string `json:"name"`
			Snippet    string `json:"snippet"`
			CreateTime string `json:"createTime"`
		} `json:"referencedMemos"`
	}
	require.NoError(t, json.Unmarshal(body, &askResponse))
	require.Equal(t, "你最近在坚持跑步 [memos/ask-old]。", askResponse.Answer)
	require.Equal(t, []string{"memos/ask-old"}, askResponse.ReferencedMemoNames)
	require.Len(t, askResponse.ReferencedMemos, 1)
	require.Equal(t, "memos/ask-old", askResponse.ReferencedMemos[0].Name)
	require.Equal(t, "今天坚持跑步五公里，参加半程马拉松 #运动", askResponse.ReferencedMemos[0].Snippet)
	require.Regexp(t, `^\d{4}-\d{2}-\d{2}$`, askResponse.ReferencedMemos[0].CreateTime)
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

func receiveAskStream(ctx context.Context, client apiconnect.AIServiceClient, req *connect.Request[apipb.AskMemosRequest]) ([]*apipb.StreamAskMemosResponse, error) {
	stream, err := client.StreamAskMemos(ctx, req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()
	var events []*apipb.StreamAskMemosResponse
	for stream.Receive() {
		message := *stream.Msg()
		events = append(events, &message)
	}
	if err := stream.Err(); err != nil {
		return events, err
	}
	return events, nil
}

func receiveInsightsStream(ctx context.Context, client apiconnect.AIServiceClient, req *connect.Request[apipb.GenerateInsightsRequest]) ([]*apipb.StreamGenerateInsightsResponse, error) {
	stream, err := client.StreamGenerateInsights(ctx, req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()
	var events []*apipb.StreamGenerateInsightsResponse
	for stream.Receive() {
		message := *stream.Msg()
		events = append(events, &message)
	}
	if err := stream.Err(); err != nil {
		return events, err
	}
	return events, nil
}

func TestStreamAskMemos(t *testing.T) {
	inst := bootInstance(t.Context(), t, instanceOptions{instanceURL: "http://127.0.0.1"})
	inst.createAdmin(t)
	token := inst.signIn(t)
	client := apiconnect.NewAIServiceClient(inst.client, inst.baseURL)

	unauthReq := connect.NewRequest(&apipb.AskMemosRequest{Question: "hi"})
	_, err := receiveAskStream(t.Context(), client, unauthReq)
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))

	unconfiguredReq := connect.NewRequest(&apipb.AskMemosRequest{Question: "hi"})
	unconfiguredReq.Header().Set("Authorization", "Bearer "+token)
	_, err = receiveAskStream(t.Context(), client, unconfiguredReq)
	require.Error(t, err)
	require.Contains(t, err.Error(), "text generation is not configured")

	stub := newAIProviderStub(t)
	configureTestAI(t, inst, token, stub.upstream.URL)
	inst.createMemo(t, token, "ask-old", "今天坚持跑步五公里，参加半程马拉松 #运动")
	inst.createMemo(t, token, "ask-new", "今天整理了房间 #生活")
	inst.createMemo(t, token, "ask-book", "读完了一本书 #阅读")

	stub.setStreamOutput(t, "你最近在坚持跑步。\n", "<!-- RE", "FS: memos/ask-old, memos/invented -->")
	askReq := connect.NewRequest(&apipb.AskMemosRequest{Question: "我最近在坚持什么运动？", TimeRange: "all"})
	askReq.Header().Set("Authorization", "Bearer "+token)
	events, err := receiveAskStream(t.Context(), client, askReq)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(events), 3)
	require.Equal(t, "searching", events[0].Stage)
	require.Equal(t, "thinking", events[1].Stage)
	require.Equal(t, int32(3), events[1].MatchedMemoCount)
	var answer strings.Builder
	var done *apipb.StreamAskMemosResponse
	for _, event := range events[2:] {
		switch event.Stage {
		case "answering":
			answer.WriteString(event.Delta)
			require.NotContains(t, event.Delta, "REFS")
		case "done":
			done = event
		default:
			t.Fatalf("unexpected stage %q", event.Stage)
		}
	}
	require.Equal(t, "你最近在坚持跑步。\n", answer.String())
	require.NotNil(t, done)
	require.Equal(t, int32(3), done.MatchedMemoCount)
	require.Len(t, done.ReferencedMemos, 1)
	require.Equal(t, "memos/ask-old", done.ReferencedMemos[0].Name)
	require.Equal(t, "今天坚持跑步五公里，参加半程马拉松 #运动", done.ReferencedMemos[0].Snippet)
	require.Regexp(t, `^\d{4}-\d{2}-\d{2}$`, done.ReferencedMemos[0].CreateTime)
	systemPrompt, userInput := stub.lastRequest()
	require.Contains(t, systemPrompt, "<!-- REFS:")
	require.Contains(t, systemPrompt, "Chinese")
	require.Contains(t, userInput, `"question":"我最近在坚持什么运动？"`)

	missingReq := connect.NewRequest(&apipb.AskMemosRequest{Question: "hi", Tag: "missing"})
	missingReq.Header().Set("Authorization", "Bearer "+token)
	_, err = receiveAskStream(t.Context(), client, missingReq)
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	require.Contains(t, err.Error(), "no memos found")
}

func TestStreamGenerateInsights(t *testing.T) {
	inst := bootInstance(t.Context(), t, instanceOptions{instanceURL: "http://127.0.0.1"})
	inst.createAdmin(t)
	token := inst.signIn(t)
	client := apiconnect.NewAIServiceClient(inst.client, inst.baseURL)

	unauthReq := connect.NewRequest(&apipb.GenerateInsightsRequest{})
	_, err := receiveInsightsStream(t.Context(), client, unauthReq)
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))

	unconfiguredReq := connect.NewRequest(&apipb.GenerateInsightsRequest{})
	unconfiguredReq.Header().Set("Authorization", "Bearer "+token)
	_, err = receiveInsightsStream(t.Context(), client, unconfiguredReq)
	require.Error(t, err)
	require.Contains(t, err.Error(), "text generation is not configured")

	stub := newAIProviderStub(t)
	configureTestAI(t, inst, token, stub.upstream.URL)
	inst.createMemo(t, token, "insight-run", "今天跑步五公里，感觉很好 #运动")
	inst.createMemo(t, token, "insight-book", "读完了一本书 #阅读")
	inst.createMemo(t, token, "insight-work", "开会讨论项目 #工作")

	stub.setStreamOutput(t,
		`{"overview":"这段时间的记录集中在运动与阅读。",`,
		`"topics":[{"title":"运动","summary":"坚持跑步。","related_memo_names":["memos/insight-run","memos/invented"]}],`,
		`"reflection_questions":["下周想尝试什么运动？"]}`,
	)
	insightsReq := connect.NewRequest(&apipb.GenerateInsightsRequest{TimeRange: "month", CustomPrompt: "关注运动"})
	insightsReq.Header().Set("Authorization", "Bearer "+token)
	events, err := receiveInsightsStream(t.Context(), client, insightsReq)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(events), 4)
	require.Equal(t, "loading", events[0].Stage)
	require.Equal(t, "analyzing", events[1].Stage)
	require.Equal(t, int32(3), events[1].AnalyzedMemoCount)
	var lastReceived int32
	sawGenerating := false
	for _, event := range events[2 : len(events)-1] {
		require.Equal(t, "generating", event.Stage)
		sawGenerating = true
		require.Equal(t, int32(3), event.AnalyzedMemoCount)
		require.GreaterOrEqual(t, event.ReceivedChars, lastReceived)
		lastReceived = event.ReceivedChars
	}
	require.True(t, sawGenerating)
	require.Greater(t, lastReceived, int32(0))
	done := events[len(events)-1]
	require.Equal(t, "done", done.Stage)
	require.Equal(t, int32(3), done.AnalyzedMemoCount)
	require.NotNil(t, done.Report)
	require.Equal(t, "这段时间的记录集中在运动与阅读。", done.Report.Overview)
	require.Len(t, done.Report.Topics, 1)
	require.Equal(t, "运动", done.Report.Topics[0].Title)
	require.Equal(t, []string{"memos/insight-run"}, done.Report.Topics[0].RelatedMemoNames)
	require.Equal(t, []string{"下周想尝试什么运动？"}, done.Report.ReflectionQuestions)
	require.Equal(t, int32(3), done.Report.AnalyzedMemoCount)
	require.Len(t, done.Report.ReferencedMemos, 1)
	require.Equal(t, "memos/insight-run", done.Report.ReferencedMemos[0].Name)
	require.Equal(t, "今天跑步五公里，感觉很好 #运动", done.Report.ReferencedMemos[0].Snippet)
	require.Regexp(t, `^\d{4}-\d{2}-\d{2}$`, done.Report.ReferencedMemos[0].CreateTime)
	systemPrompt, userInput := stub.lastRequest()
	require.Contains(t, systemPrompt, "Chinese")
	require.Contains(t, userInput, `"custom_prompt":"关注运动"`)

	missingReq := connect.NewRequest(&apipb.GenerateInsightsRequest{Tag: "missing"})
	missingReq.Header().Set("Authorization", "Bearer "+token)
	_, err = receiveInsightsStream(t.Context(), client, missingReq)
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	require.Contains(t, err.Error(), "no memos found")
}
