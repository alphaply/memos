package ai

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func openAIChatReply(content string) string {
	encoded, _ := json.Marshal(content)
	return `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":` + string(encoded) + `}}]}`
}

func openAIChatChunk(delta string, finishReason string) string {
	choices := map[string]any{"index": 0, "delta": map[string]any{"content": delta}, "finish_reason": finishReason}
	encoded, _ := json.Marshal(map[string]any{
		"id":      "chatcmpl-test",
		"object":  "chat.completion.chunk",
		"created": 1,
		"model":   "llama",
		"choices": []any{choices},
	})
	return string(encoded)
}

func writeOpenAIStream(w http.ResponseWriter, chunks ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	flusher, _ := w.(http.Flusher)
	write := func(payload string) {
		_, _ = io.WriteString(w, "data: "+payload+"\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}
	for _, chunk := range chunks {
		write(openAIChatChunk(chunk, ""))
	}
	write(openAIChatChunk("", "stop"))
	write("[DONE]")
}

func TestGenerateInsights(t *testing.T) {
	var systemPrompt, userInput string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var request struct {
			Model    string
			Messages []struct{ Role, Content string }
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		require.Len(t, request.Messages, 2)
		systemPrompt = request.Messages[0].Content
		userInput = request.Messages[1].Content
		_, _ = io.WriteString(w, openAIChatReply("```json\n{\"overview\":\"这段时间的记录集中在运动与阅读。\",\"topics\":[{\"title\":\"运动\",\"summary\":\"坚持跑步，状态不错。\",\"related_memo_names\":[\"memos/a\",\"memos/a\",\"memos/invented\"]},{\"title\":\"阅读\",\"summary\":\"读完了一本书。\",\"related_memo_names\":[\"memos/b\"]}],\"reflection_questions\":[\"下周想尝试什么运动？\",\"最近读的书给你什么启发？\"]}\n```"))
	}))
	defer upstream.Close()

	memos := []InsightMemo{
		{Name: "memos/a", CreatedAt: "2026-12-01T10:00:00Z", Content: "今天跑步五公里，感觉很好"},
		{Name: "memos/b", CreatedAt: "2026-12-02T10:00:00Z", Content: "读完了一本书"},
	}
	report, err := GenerateInsights(t.Context(), ProviderConfig{Type: ProviderOpenAICompatible, Endpoint: upstream.URL}, "llama", memos, "关注运动")
	require.NoError(t, err)
	require.Contains(t, systemPrompt, "Chinese")
	require.JSONEq(t, `{"memos":[{"name":"memos/a","created_at":"2026-12-01T10:00:00Z","content":"今天跑步五公里，感觉很好"},{"name":"memos/b","created_at":"2026-12-02T10:00:00Z","content":"读完了一本书"}],"custom_prompt":"关注运动"}`, userInput)
	require.Equal(t, "这段时间的记录集中在运动与阅读。", report.Overview)
	require.Equal(t, []InsightTopic{
		{Title: "运动", Summary: "坚持跑步，状态不错。", RelatedMemoNames: []string{"memos/a"}},
		{Title: "阅读", Summary: "读完了一本书。", RelatedMemoNames: []string{"memos/b"}},
	}, report.Topics)
	require.Equal(t, []string{"下周想尝试什么运动？", "最近读的书给你什么启发？"}, report.ReflectionQuestions)
}

func TestGenerateInsightsEnglishPrompt(t *testing.T) {
	var systemPrompt string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var request struct {
			Messages []struct{ Role, Content string }
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		systemPrompt = request.Messages[0].Content
		_, _ = io.WriteString(w, openAIChatReply(`{"overview":"A short week.","topics":[],"reflection_questions":[]}`))
	}))
	defer upstream.Close()

	memos := []InsightMemo{{Name: "memos/a", CreatedAt: "2026-12-01", Content: "Went for a run and read a book"}}
	_, err := GenerateInsights(t.Context(), ProviderConfig{Type: ProviderOpenAICompatible, Endpoint: upstream.URL}, "llama", memos, "")
	require.NoError(t, err)
	require.Contains(t, systemPrompt, "English")
}

func TestParseInsightReportValidation(t *testing.T) {
	memos := []InsightMemo{{Name: "memos/a"}, {Name: "memos/b"}}

	_, err := parseInsightReport("not json", memos)
	require.ErrorIs(t, err, ErrUnusableResponse)

	_, err = parseInsightReport(`{"topics":[],"reflection_questions":[]}`, memos)
	require.ErrorIs(t, err, ErrUnusableResponse)

	report, err := parseInsightReport(`{
		"overview": "  Overview  ",
		"topics": [
			{"title": "", "summary": "dropped", "related_memo_names": ["memos/a"]},
			{"title": "One", "summary": "Summary", "related_memo_names": ["memos/a", "memos/b", "memos/a", "memos/unknown"]},
			{"title": "Two", "summary": "S", "related_memo_names": []},
			{"title": "Three", "summary": "S", "related_memo_names": []},
			{"title": "Four", "summary": "S", "related_memo_names": []},
			{"title": "Five", "summary": "S", "related_memo_names": []},
			{"title": "Six", "summary": "S", "related_memo_names": []}
		],
		"reflection_questions": ["  ", "Q1", "Q2", "Q3", "Q4"]
	}`, memos)
	require.NoError(t, err)
	require.Equal(t, "Overview", report.Overview)
	require.Len(t, report.Topics, 5)
	require.Equal(t, []string{"memos/a", "memos/b"}, report.Topics[0].RelatedMemoNames)
	require.Equal(t, []string{"Q1", "Q2", "Q3"}, report.ReflectionQuestions)
}

func TestAskMemos(t *testing.T) {
	var systemPrompt, userInput string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var request struct {
			Messages []struct{ Role, Content string }
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		require.Len(t, request.Messages, 2)
		systemPrompt = request.Messages[0].Content
		userInput = request.Messages[1].Content
		_, _ = io.WriteString(w, openAIChatReply("{\"answer\":\"你最近在坚持跑步 [memos/a]。\",\"referenced_memo_names\":[\"memos/a\",\"memos/invented\",\"memos/a\"]}"))
	}))
	defer upstream.Close()

	memos := []InsightMemo{{Name: "memos/a", CreatedAt: "2026-12-01T10:00:00Z", Content: "今天跑步五公里"}}
	result, err := AskMemos(t.Context(), ProviderConfig{Type: ProviderOpenAICompatible, Endpoint: upstream.URL}, "llama", "我最近在坚持什么？", memos)
	require.NoError(t, err)
	require.Contains(t, systemPrompt, "Chinese")
	require.JSONEq(t, `{"question":"我最近在坚持什么？","memos":[{"name":"memos/a","created_at":"2026-12-01T10:00:00Z","content":"今天跑步五公里"}]}`, userInput)
	require.Equal(t, "你最近在坚持跑步 [memos/a]。", result.Answer)
	require.Equal(t, []string{"memos/a"}, result.ReferencedMemoNames)
}

func TestAskMemosReplyValidation(t *testing.T) {
	memos := []InsightMemo{{Name: "memos/a"}}
	_, err := parseAskMemosResult("not json", memos)
	require.ErrorIs(t, err, ErrUnusableResponse)

	_, err = parseAskMemosResult(`{"answer":"   "}`, memos)
	require.ErrorIs(t, err, ErrUnusableResponse)

	result, err := parseAskMemosResult("```json\n{\"answer\":\"Done.\",\"referenced_memo_names\":[\"memos/unknown\"]}\n```", memos)
	require.NoError(t, err)
	require.Equal(t, "Done.", result.Answer)
	require.Empty(t, result.ReferencedMemoNames)
}

func TestStreamAskMemos(t *testing.T) {
	var instruction, userInput string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Stream   bool
			Messages []struct{ Role, Content string }
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		require.True(t, request.Stream)
		require.Len(t, request.Messages, 2)
		instruction = request.Messages[0].Content
		userInput = request.Messages[1].Content
		writeOpenAIStream(w, "你今天", "跑了步。\n", "<!-- RE", "FS: memos/a, memos/b, memos/invented -->")
	}))
	defer upstream.Close()

	memos := []InsightMemo{
		{Name: "memos/a", CreatedAt: "2026-12-01T10:00:00Z", Content: "今天跑步五公里"},
		{Name: "memos/b", CreatedAt: "2026-12-02T10:00:00Z", Content: "读完了一本书"},
	}
	var deltas []string
	result, err := StreamAskMemos(t.Context(), ProviderConfig{Type: ProviderOpenAICompatible, Endpoint: upstream.URL}, "llama", "我最近做了什么？", memos, func(delta string) error {
		deltas = append(deltas, delta)
		return nil
	})
	require.NoError(t, err)
	require.Contains(t, instruction, "Chinese")
	require.Contains(t, instruction, "<!-- REFS:")
	require.JSONEq(t, `{"question":"我最近做了什么？","memos":[{"name":"memos/a","created_at":"2026-12-01T10:00:00Z","content":"今天跑步五公里"},{"name":"memos/b","created_at":"2026-12-02T10:00:00Z","content":"读完了一本书"}]}`, userInput)
	streamed := strings.Join(deltas, "")
	require.Equal(t, "你今天跑了步。\n", streamed)
	require.NotContains(t, streamed, "<!--")
	require.Equal(t, "你今天跑了步。", result.Answer)
	require.Equal(t, []string{"memos/a", "memos/b"}, result.ReferencedMemoNames)
}

func TestStreamAskMemosPropagatesDeltaError(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeOpenAIStream(w, "hello", " world")
	}))
	defer upstream.Close()

	stopErr := io.ErrUnexpectedEOF
	memos := []InsightMemo{{Name: "memos/a", Content: "memo"}}
	_, err := StreamAskMemos(t.Context(), ProviderConfig{Type: ProviderOpenAICompatible, Endpoint: upstream.URL}, "llama", "question", memos, func(string) error {
		return stopErr
	})
	require.ErrorIs(t, err, stopErr)
}

func TestRefsStreamFilterHoldsPartialMarker(t *testing.T) {
	raw := "答<!-- 复 -->内容\n\n<!-- REFS: memos/a, memos/b -->"
	var streamed strings.Builder
	filter := &refsStreamFilter{onDelta: func(delta string) error {
		streamed.WriteString(delta)
		return nil
	}}
	// Write rune by rune so every split point of the marker is exercised.
	for _, r := range raw {
		require.NoError(t, filter.Write(string(r)))
	}
	answer, refs := filter.Finish()
	require.Equal(t, "答<!-- 复 -->内容", answer)
	require.Equal(t, "memos/a, memos/b", refs)
	require.Contains(t, streamed.String(), "<!-- 复 -->")
	require.NotContains(t, streamed.String(), "REFS")
	require.NotContains(t, streamed.String(), "<!--"+" REFS")
}

func TestRefsStreamFilterDropsPartialMarkerAtEnd(t *testing.T) {
	var streamed strings.Builder
	filter := &refsStreamFilter{onDelta: func(delta string) error {
		streamed.WriteString(delta)
		return nil
	}}
	require.NoError(t, filter.Write("answer\n<!-- REFS: memos/a"))
	answer, refs := filter.Finish()
	require.Equal(t, "answer", answer)
	require.Empty(t, refs)
	require.Equal(t, "answer\n", streamed.String())
}

func TestStreamGenerateInsights(t *testing.T) {
	reply := "```json\n{\"overview\":\"这段时间主要在运动。\",\"topics\":[{\"title\":\"运动\",\"summary\":\"坚持跑步。\",\"related_memo_names\":[\"memos/a\",\"memos/invented\"]}],\"reflection_questions\":[\"下一步想尝试什么？\"]}\n```"
	runes := []rune(reply)
	chunks := []string{string(runes[:6]), string(runes[6:30]), string(runes[30:])}
	var instruction, userInput string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Stream   bool
			Messages []struct{ Role, Content string }
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		require.True(t, request.Stream)
		require.Len(t, request.Messages, 2)
		instruction = request.Messages[0].Content
		userInput = request.Messages[1].Content
		writeOpenAIStream(w, chunks...)
	}))
	defer upstream.Close()

	memos := []InsightMemo{{Name: "memos/a", CreatedAt: "2026-12-01T10:00:00Z", Content: "今天跑步五公里"}}
	var progress []int
	report, err := StreamGenerateInsights(t.Context(), ProviderConfig{Type: ProviderOpenAICompatible, Endpoint: upstream.URL}, "llama", memos, "关注运动", func(received int) error {
		progress = append(progress, received)
		return nil
	})
	require.NoError(t, err)
	require.Contains(t, instruction, "Chinese")
	require.JSONEq(t, `{"memos":[{"name":"memos/a","created_at":"2026-12-01T10:00:00Z","content":"今天跑步五公里"}],"custom_prompt":"关注运动"}`, userInput)
	require.Equal(t, "这段时间主要在运动。", report.Overview)
	require.Equal(t, []InsightTopic{{Title: "运动", Summary: "坚持跑步。", RelatedMemoNames: []string{"memos/a"}}}, report.Topics)
	require.Equal(t, []string{"下一步想尝试什么？"}, report.ReflectionQuestions)
	require.NotEmpty(t, progress)
	require.Equal(t, utf8.RuneCountInString(reply), progress[len(progress)-1])
}

func TestStreamGenerateInsightsInvalidReply(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeOpenAIStream(w, "not json at all")
	}))
	defer upstream.Close()

	memos := []InsightMemo{{Name: "memos/a", Content: "memo"}}
	_, err := StreamGenerateInsights(t.Context(), ProviderConfig{Type: ProviderOpenAICompatible, Endpoint: upstream.URL}, "llama", memos, "", nil)
	require.ErrorIs(t, err, ErrUnusableResponse)
}

func TestStreamTextGemini(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Contains(t, r.URL.Path, ":streamGenerateContent")
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hello \"}],\"role\":\"model\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"world\"}],\"role\":\"model\"},\"finishReason\":\"STOP\"}]}\n\n")
	}))
	defer upstream.Close()

	var deltas []string
	text, err := streamText(t.Context(), ProviderConfig{Type: ProviderGemini, Endpoint: upstream.URL, APIKey: "test-key"}, "text-model", "instruction", "input", func(delta string) error {
		deltas = append(deltas, delta)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, "hello world", text)
	require.Equal(t, []string{"hello ", "world"}, deltas)
}

func TestStreamTextAnthropic(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/messages", r.URL.Path)
		w.Header().Set("Content-Type", "text/event-stream")
		events := []string{
			`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":1,"output_tokens":0}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello "}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"world"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":2}}`,
			`{"type":"message_stop"}`,
		}
		for _, event := range events {
			_, _ = io.WriteString(w, "event: message\ndata: "+event+"\n\n")
		}
	}))
	defer upstream.Close()

	var deltas []string
	text, err := streamText(t.Context(), ProviderConfig{Type: ProviderAnthropicCompatible, Endpoint: upstream.URL}, "claude", "instruction", "input", func(delta string) error {
		deltas = append(deltas, delta)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, "hello world", text)
	require.Equal(t, []string{"hello ", "world"}, deltas)
}

func TestDominantLanguage(t *testing.T) {
	require.Equal(t, "Chinese", dominantLanguage("今天 #跑步 5公里"))
	require.Equal(t, "English", dominantLanguage("Ran 5km today #running"))
	require.Equal(t, "Chinese", dominantLanguage("今天跑步", "Focus on running"))
}
